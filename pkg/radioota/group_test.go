package radioota

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/bits"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"

	"go.bug.st/serial"
)

// groupAir is the air between one controller and several simulated stations.
type groupAir struct {
	*fakeOTA // console and clock of the controller
	stations map[string]*groupStation
	frames   int // data and parity frames sent to the group
}
type groupStation struct {
	*fakeOTA
	group  []byte
	rows   map[byte]bool
	page   uint32
	lose   func() bool
	silent func() bool
	old    bool // firmware without group transfers
}

func (a *groupAir) SetMode(m *serial.Mode) error { return a.fakeOTA.SetMode(m) }
func (a *groupAir) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	if !strings.HasPrefix(line, "TX ") {
		return a.fakeOTA.Write(b)
	}
	raw, err := hex.DecodeString(line[3:])
	if err != nil {
		return 0, err
	}
	a.rx.WriteString("TXDONE 0\n")
	op, offset, payload := raw[4], binary.BigEndian.Uint32(raw[13:17]), raw[35:len(raw)-16]
	if op == opGroupData || op == opGroupParity {
		a.frames++
		if string(bytes.TrimRight(raw[27:35], "\x00")) != "*GROUP" || !bytes.Equal(raw[len(raw)-16:], make([]byte, 16)) {
			return 0, errors.New("wrong group frame")
		}
		for _, s := range a.stations {
			if s.group != nil && bytes.Equal(raw[5:13], s.group) && !s.lose() {
				s.receive(op, offset, payload)
			}
		}
		return len(b), nil
	}
	name := string(bytes.TrimRight(raw[27:35], "\x00"))
	s := a.stations[name]
	if s == nil {
		return 0, errors.New("frame for an unknown station " + name)
	}
	if s.silent != nil && s.silent() {
		return len(b), nil
	}
	switch {
	case op == opGroupJoin && s.old:
		s.reply(op, 1, offset, nil)
	case op == opGroupJoin:
		s.group = append([]byte{}, payload...)
		s.reply(op, 0, offset, nil)
	default:
		if op == opWindowQuery {
			s.turn(offset)
		}
		if _, err = s.fakeOTA.Write(b); err != nil {
			return 0, err
		}
	}
	for _, l := range strings.SplitAfter(s.rx.String(), "\n") {
		if strings.HasPrefix(l, "RX ") {
			a.rx.WriteString(l)
		}
	}
	s.rx.Reset()
	return len(b), nil
}
func (s *groupStation) turn(base uint32) {
	if s.page != base || s.rows == nil {
		s.page, s.rows, s.mask, s.currentBase = base, map[byte]bool{}, 0, base
	}
}
func (s *groupStation) receive(op byte, offset uint32, payload []byte) {
	base := offset / 4096 * 4096
	if base != s.committed {
		return
	}
	s.turn(base)
	end := min(base+4096, uint32(len(s.received)))
	count := int(end-base+127) / 128
	if op == opGroupData {
		copy(s.received[offset:], payload)
		s.mask |= 1 << ((offset - base) / 128)
	} else {
		if !bytes.Equal(payload, groupParity(s.image[base:end], int(payload[0]))) {
			panic("wrong parity row")
		}
		if len(s.rows) < groupHeldRows {
			s.rows[payload[0]] = true
		}
	}
	// The firmware test checks the arithmetic; here enough rows complete a page.
	if count-bits.OnesCount32(s.mask) <= len(s.rows) {
		copy(s.received[base:end], s.image[base:end])
		s.mask = uint32((uint64(1) << count) - 1)
	}
}

func newGroupAir(t *testing.T, loss float64, names ...string) (*groupAir, *groupTransfer, map[string]error) {
	t.Helper()
	image := make([]byte, 40000)
	random := rand.New(rand.NewSource(3))
	random.Read(image)
	console := newFakeOTA(0x54474732)
	air := &groupAir{fakeOTA: console, stations: map[string]*groupStation{}}
	br, err := openBridge("x", func(string) (otaPort, error) { return air, nil }, console.clock)
	if err != nil {
		t.Fatal(err)
	}
	left := map[string]error{}
	g := &groupTransfer{image: image, progress: func(name string, _ uint32, err error) {
		if err != nil {
			left[name] = err
		}
	}}
	p := Profile{Frequency: 433775000, Bandwidth: 125000, SF: 12, CR: 5, Power: 2}
	fast := Profile{Frequency: 434500000, Bandwidth: 500000, SF: 7, CR: 5, Power: 2}
	for i, name := range names {
		s := &groupStation{fakeOTA: newFakeOTA(0x54474732), lose: func() bool { return random.Float64() < loss }}
		s.clock, s.target, s.image, s.pending = console.clock, name, image, false
		s.hostBaud, s.deviceBaud = 1, 1
		s.key = bytes.Repeat([]byte{byte(i + 1)}, 32)
		air.stations[name] = s
		e := &nativeEngine{bridge: br, clock: console.clock, key: s.key, source: s.source, target: name, normal: p, transfer: fast, savedNormal: p,
			counterFile: filepath.Join(t.TempDir(), "counter"), pauseFile: filepath.Join(t.TempDir(), "pause"), event: func(string, map[string]any) {}, boardID: 0x54474732, depotSlot: -1}
		g.members = append(g.members, &groupMember{engine: e, name: name})
	}
	g.lead = g.members[0].engine
	return air, g, left
}

func (a *groupAir) complete(name string) bool {
	s := a.stations[name]
	return s.committed == uint32(len(s.image)) && bytes.Equal(s.received, s.image)
}

func TestGroupSendsOnceToSeveralStations(t *testing.T) {
	blocks := (40000 + 127) / 128
	for _, loss := range []float64{0, 0.05, 0.3} {
		air, g, left := newGroupAir(t, loss, "ONE", "TWO", "THREE")
		if err := g.run(); err != nil || len(left) != 0 {
			t.Fatal(loss, err, left)
		}
		for name := range air.stations {
			if !air.complete(name) {
				t.Fatal(loss, name)
			}
		}
		t.Logf("loss %.0f%%: %d frames for %d blocks", 100*loss, air.frames, blocks)
		if loss == 0 && air.frames != blocks {
			t.Fatal("frames wasted without any loss", air.frames)
		}
		if air.frames > 3*blocks {
			t.Fatal("dearer than one transfer per station", air.frames)
		}
	}
}

func TestGroupLeavesAStationBehindAndResumesAnother(t *testing.T) {
	air, g, left := newGroupAir(t, 0.05, "ONE", "TWO", "THREE", "OLD")
	air.stations["OLD"].old = true
	three := air.stations["THREE"]
	three.silent = func() bool { return three.committed >= 12288 }
	two := air.stations["TWO"]
	two.received, two.committed = append([]byte{}, two.image...), 8192
	one := air.stations["ONE"] // holds another image, to be erased first
	one.received, one.committed = make([]byte, len(one.image)), 20480
	g.members[0].discard = true
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	if !air.complete("ONE") || !air.complete("TWO") || three.committed != 12288 {
		t.Fatal("progress", three.committed)
	}
	if len(left) != 2 || !errors.Is(left["THREE"], errRadioTimeout) || !strings.Contains(left["OLD"].Error(), "firmware") {
		t.Fatal(left)
	}
}

// The firmware test holds the same row, computed by its own arithmetic.
func TestGroupParityVector(t *testing.T) {
	page := make([]byte, 3970)
	for i := range page {
		page[i] = byte(i*7 + i>>8)
	}
	t.Log(hex.EncodeToString(groupParity(page, 5)[:17]))
	if got := hex.EncodeToString(groupParity(page, 5)[:17]); got != groupVector {
		t.Fatal(got)
	}
}

const groupVector = "0574478b5c6e0e2081556cf35921a85f80"
