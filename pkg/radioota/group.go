package radioota

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"time"
)

// A group transfer sends the pages of one image once, to several stations that
// hear this controller directly. Every station keeps its own authenticated
// session, signed manifest and durable progress. Nothing is activated here:
// the individual update of each station then finds its image already received.
//
// Losses differ from one station to the next, so repairs are Cauchy
// Reed-Solomon parity rows over the 32 blocks of a page: as many rows as the
// worst station has holes, whichever blocks each of them misses.

const (
	maxGroup      = 4 // the first session must not expire while the last one opens
	groupRows     = 32
	groupHeldRows = 8 // rows a station keeps for one page
	groupRounds   = 12
)

var gfExp, gfLog = func() (exp [510]byte, log [256]byte) {
	x := 1
	for i := 0; i < 255; i++ {
		exp[i], exp[i+255], log[x] = byte(x), byte(x), byte(i)
		if x <<= 1; x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	return
}()

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// groupParity returns the body of a parity frame: row number, then the row.
// A short last block counts as padded with 0xff, as erased flash.
func groupParity(page []byte, row int) []byte {
	out := make([]byte, 129)
	out[0] = byte(row)
	for j := 0; j*128 < len(page); j++ {
		factor := gfExp[255-int(gfLog[byte(128+row)^byte(j)])]
		for k := 0; k < 128; k++ {
			b := byte(0xff)
			if at := j*128 + k; at < len(page) {
				b = page[at]
			}
			out[1+k] ^= gfMul(factor, b)
		}
	}
	return out
}

// groupFrame carries no station key: see group_transfer.h in the firmware.
func groupFrame(source string, group [8]byte, op byte, offset uint32, payload []byte) []byte {
	b := make([]byte, 35, 51+len(payload))
	copy(b, otaPrefix)
	b[4] = op
	copy(b[5:13], group[:])
	binary.BigEndian.PutUint32(b[13:17], offset)
	binary.BigEndian.PutUint16(b[17:19], uint16(len(payload)))
	copy(b[19:27], identity(source))
	copy(b[27:35], "*GROUP")
	return append(append(b, payload...), make([]byte, 16)...)
}

type groupMember struct {
	engine  *nativeEngine
	name    string
	discard bool // erase the previous candidate first
	written uint32
	missing uint32
	err     error
}

type groupTransfer struct {
	lead    *nativeEngine // holds the shared bridge state
	members []*groupMember
	image   []byte
	// progress reports a page received by one station, or why it left.
	progress func(name string, written uint32, err error)
}

func (g *groupTransfer) alive() (out []*groupMember) {
	for _, m := range g.members {
		if m.err == nil {
			out = append(out, m)
		}
	}
	return
}

// drop leaves a station out. It keeps its durable pages and returns to its
// service profile by itself; its own update completes the image later.
func (g *groupTransfer) drop(m *groupMember, err error) error {
	if errors.Is(err, errOperatorPause) {
		return err
	}
	m.err = err
	g.lead.emit("group_member_left", map[string]any{"target": m.name, "written": m.written, "error": err.Error()})
	g.progress(m.name, m.written, err)
	return nil
}

// each runs one exchange with every station still in the group.
func (g *groupTransfer) each(step func(*groupMember) error) error {
	for _, m := range g.alive() {
		if err := step(m); err != nil {
			if err = g.drop(m, err); err != nil {
				return err
			}
		}
	}
	if len(g.alive()) == 0 {
		return errors.New("no station is left in the group transfer")
	}
	return nil
}

func (g *groupTransfer) run() error {
	lead := g.lead
	if err := lead.configureProfiles(); err != nil {
		return err
	}
	for _, m := range g.members {
		m.engine.normalTimeout, m.engine.windowTimeout = lead.normalTimeout, 3*time.Second
		m.engine.responseTimeout = lead.responseTimeout
	}
	if err := g.each(func(m *groupMember) error {
		if m.engine.prepareRouting {
			return m.engine.prepareRoute()
		}
		return nil
	}); err != nil {
		return err
	}
	// Before the sessions of the transfer: they expire after 60 s.
	if err := g.each(func(m *groupMember) error {
		if !m.discard {
			return nil
		}
		if _, err := m.engine.hello(2); err != nil {
			return err
		}
		return m.engine.endSession()
	}); err != nil {
		return err
	}
	if err := g.each(func(m *groupMember) error {
		r, err := m.engine.hello(2)
		if err != nil {
			return err
		}
		proof, err := requireBoot(r, "initial")
		if err != nil {
			return err
		}
		if *proof.Pending {
			return errors.New("target already has an unconfirmed candidate")
		}
		return nil
	}); err != nil {
		return err
	}
	if len(g.alive()) < 2 {
		return errors.New("fewer than two stations answered: they are updated one by one")
	}
	if err := g.each(func(m *groupMember) error {
		_, err := m.engine.request(opPrepare, 0, lead.fastPayload(), lead.normalTimeout, 1)
		return err
	}); err != nil {
		return err
	}
	if err := lead.bridgeProfile(true); err != nil {
		return err
	}
	lead.clock.Sleep(2200 * time.Millisecond)
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	id[0] |= 1
	total := uint32(len(g.image))
	sha := sha256.Sum256(g.image)
	manifest := binary.BigEndian.AppendUint32(nil, total)
	manifest = append(manifest, sha[:]...)
	manifest = binary.BigEndian.AppendUint32(manifest, lead.boardID)
	started := lead.clock.Now()
	err := g.each(func(m *groupMember) error {
		e := m.engine
		e.fast, e.responseTimeout = true, lead.responseTimeout
		if _, err := e.request(opStatus, 0, nil, 0, 5); err != nil {
			return err
		}
		if e.depotSlot >= 0 {
			selector := byte(e.depotSlot)
			if m.discard {
				selector |= 0x80
			}
			if _, err := e.request(opDepotSelect, 0, []byte{selector}, 0, 5); err != nil {
				return err
			}
		}
		if err := e.sendSignedManifest(); err != nil {
			return err
		}
		r, err := e.request(opWindowStart, 0, manifest, 0, 5)
		if err != nil {
			return err
		}
		if r.Written > total || r.Written != total && r.Written%4096 != 0 {
			return errors.New("invalid durable receiver offset")
		}
		m.written = r.Written
		if m.written < total {
			var refused *protocolError
			if _, err = e.request(opGroupJoin, 0, id[:], 0, 5); errors.As(err, &refused) {
				return errors.New("this station's firmware cannot receive a group transfer")
			}
		}
		if err == nil {
			g.progress(m.name, m.written, nil)
		}
		return err
	})
	if err == nil {
		lead.emit("group_started", map[string]any{"group": hex.EncodeToString(id[:]), "stations": len(g.alive()), "total": total})
		err = g.pages(id)
	}
	// Stations return to their service profile, or do so after 60 s of silence.
	for _, m := range g.alive() {
		_, _ = m.engine.request(opReturn, 0, nil, 0, 2)
	}
	if back := lead.bridgeProfile(false); back != nil {
		return errors.Join(err, back)
	}
	if err == nil {
		lead.emit("group_finished", map[string]any{"stations": len(g.alive()), "elapsed_s": lead.clock.Now().Sub(started).Seconds()})
	}
	return err
}

func (g *groupTransfer) pages(id [8]byte) error {
	lead, total := g.lead, uint32(len(g.image))
	spare, silent := 0, false
	send := func(op byte, offset uint32, payload []byte) error {
		err := lead.sendRaw(op, offset, groupFrame(lead.source, id, op, offset, payload))
		// One missing TXDONE is a local USB fault; the bitmaps show the effect.
		if errors.Is(err, errRadioTimeout) && !silent {
			silent = true
			return nil
		}
		silent = silent && err != nil
		return err
	}
	for {
		base := total
		for _, m := range g.alive() {
			base = min(base, m.written)
		}
		if base == total {
			return nil
		}
		length := min(uint32(4096), total-base)
		page := g.image[base : base+length]
		count := int(length+127) / 128
		mask := uint32((uint64(1) << count) - 1)
		query := binary.BigEndian.AppendUint32(nil, mask)
		blocks, rows, next := mask, spare, 0
		worst := 0
		for round := 0; ; round++ {
			for i := 0; i < count; i++ {
				if blocks&(1<<i) != 0 {
					at := i * 128
					if err := send(opGroupData, base+uint32(at), page[at:min(at+128, len(page))]); err != nil {
						return err
					}
				}
			}
			for ; rows > 0 && next < groupRows; rows-- {
				if err := send(opGroupParity, base, groupParity(page, next)); err != nil {
					return err
				}
				next++
			}
			worst = 0
			union := uint32(0)
			if err := g.each(func(m *groupMember) error {
				if m.written != base {
					return nil
				}
				r, err := m.engine.request(opWindowQuery, base, query, 0, 4)
				if err != nil {
					return err
				}
				if !r.HasBitmap || r.Bitmap & ^mask != 0 || r.Written > total {
					return errors.New("invalid page bitmap")
				}
				m.missing = mask & ^r.Bitmap
				if m.missing == 0 {
					if r.Written != base+length {
						return errors.New("complete bitmap without durable commit")
					}
					m.written = r.Written
					g.progress(m.name, m.written, nil)
					return nil
				}
				if round+1 == groupRounds {
					return errors.New("page repair attempts exhausted")
				}
				union |= m.missing
				worst = max(worst, bits.OnesCount32(m.missing))
				return nil
			}); err != nil {
				return err
			}
			if union == 0 {
				break
			}
			if round == 0 {
				// Send that many rows at once with the next page, less one: the
				// loss of a page is rarely that of the next.
				spare = min(4, max(0, worst+spare-1))
			}
			lead.emit("group_repair", map[string]any{"offset": base, "missing": union, "worst": worst, "round": round + 1})
			blocks, rows = 0, worst
			if worst > groupHeldRows || next+worst > groupRows {
				blocks, rows = union, 0
			}
		}
		if next == spare && spare > 0 && worst == 0 {
			spare--
		}
		lead.emit("group_page", map[string]any{"written": base + length, "total": total, "rows": next, "stations": len(g.alive())})
	}
}

// groupRefusal says why a campaign step cannot share its transfer.
func groupRefusal(step CampaignStep, cfg Settings) error {
	o := step.Options
	switch {
	case cfg.Via != "":
		return fmt.Errorf("%s is reached through a relay", step.Target)
	case o.DeltaBase != "" || o.ServeFrom != "":
		return fmt.Errorf("%s does not take a complete image from this controller", step.Target)
	case o.RequireOffline:
		return fmt.Errorf("%s requires its own offline check", step.Target)
	}
	return nil
}
