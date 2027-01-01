package radioota

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.bug.st/serial"
)

const statusBusy = 5 // the station has an open session, or a transfer in progress

// statusStaleCounter: HELLO carried a counter the station has already passed;
// its answer gives the highest one it accepted.
const statusStaleCounter = 14

var errRadioTimeout = errors.New("radio response timeout")
var errOperatorPause = errors.New("operator paused the update")

type nativeEngine struct {
	preparation                                   preparationConfig
	prepareRouting, preflightOnly                 bool
	bridge                                        *bridge
	clock                                         engineClock
	key, routeKey                                 []byte
	source, target, relay                         string
	nonce                                         [8]byte
	normal, transfer                              Profile
	targetNormal                                  *Profile
	savedNormal                                   Profile
	relayKey                                      []byte
	chain                                         []hop // relays after the first one, towards the target
	rendezvousRelay                               *nativeEngine
	lastMaintain                                  time.Time
	maintainSequence                              uint32
	rendezvousMayHaveMoved                        bool
	rendezvousSuspended                           bool
	normalTimeout, responseTimeout, windowTimeout time.Duration
	// Page bitmap requests of this engine's own transfer; windowTimeout is
	// also the wait handed to a serving station, which asks twice.
	queryTimeout                     time.Duration
	queryAttempts                    int
	lease                            time.Duration
	fast, activationStarted, closing bool
	counterFile, pauseFile           string
	event                            func(string, map[string]any)
	boardID                          uint32
	retries                          int
	// Serving station: sends the image it runs; this engine only authorises.
	serveFrom, serveAddress string
	watching                bool
	serveKey                []byte
	// Depot slot (0 or 1) receiving the image without installing it, or -1.
	depotSlot    int
	discardDepot bool
	// depotSelected: the station addresses that slot, until a new session.
	depotSelected bool
	// windowManifest is the last accepted WINDOW_START manifest.
	windowManifest []byte
	// Operator-signed manifest sent before each WINDOW_START, or nil.
	signedManifest []byte
	// allowOlder: the operator accepts a version older than the running one;
	// older: that is the case of this update.
	allowOlder, older bool
	// transferred is the size of what went over the air: the image, or its
	// compressed pages.
	transferred uint32
	// Patch sent instead of the image, with its signed base, or nil. The
	// station rebuilds the image from it in its inactive application slot.
	patch     []byte
	patchBase *Manifest
}

// sendSignedManifest precedes WINDOW_START, including after a link recovery:
// the station forgets a verified manifest when a new session is armed. A
// station whose firmware predates signed manifests does not echo the probe
// value; the image then goes unsigned, as before, and the event says so.
func (e *nativeEngine) sendSignedManifest() error {
	if e.signedManifest == nil {
		return nil
	}
	probe, err := e.request(opStatus, signedManifestV1, nil, 0, 8)
	if err != nil {
		return err
	}
	if probe.Written != signedManifestV1 {
		e.emit("manifest_unsupported", map[string]any{"message": "The station firmware predates signed manifests; the image is sent unsigned"})
		return nil
	}
	// Offset 1 accepts an older version. Firmware without that check refuses it.
	var consent uint32
	if e.older {
		consent = 1
	}
	_, err = e.request(opManifest, consent, e.signedManifest, 0, 8)
	var refused *protocolError
	if consent != 0 && errors.As(err, &refused) && refused.Status == 1 {
		_, err = e.request(opManifest, 0, e.signedManifest, 0, 8)
	}
	if err != nil {
		return fmt.Errorf("signed manifest refused: %w", err)
	}
	e.emit("manifest_accepted", map[string]any{"key_id": e.signedManifest[1]})
	return nil
}

func (e *nativeEngine) emit(name string, fields map[string]any) { e.event(name, fields) }
func (e *nativeEngine) checkPause() error {
	if !e.activationStarted && !e.closing {
		if _, err := os.Stat(e.pauseFile); err == nil {
			return errOperatorPause
		}
	}
	return nil
}
func (e *nativeEngine) wire(op byte, offset uint32, payload []byte) ([]byte, error) {
	nonce := e.nonce
	if op == opHello {
		nonce = [8]byte{}
	}
	b, err := frame(e.key, e.source, e.target, nonce, op, offset, payload)
	if err != nil {
		return nil, err
	}
	if e.relay != "" {
		return wrapRoute(e.routeKey, e.source, b)
	}
	return b, nil
}
func (e *nativeEngine) request(op byte, offset uint32, payload []byte, timeout time.Duration, attempts int) (radioReply, error) {
	var zero radioReply
	if err := e.checkPause(); err != nil {
		return zero, err
	}
	if timeout == 0 {
		timeout = e.responseTimeout
	}
	wire, err := e.wire(op, offset, payload)
	if err != nil {
		return zero, err
	}
	var refusedSince time.Time
attempts:
	for attempt := 1; attempt <= attempts; attempt++ {
		if err = e.maintainRendezvous(); err != nil {
			return zero, err
		}
		if err = e.checkPause(); err != nil {
			return zero, err
		}
		if err = e.bridge.write("TX " + hex.EncodeToString(wire) + "\n"); err != nil {
			return zero, err
		}
		e.emit("rf_tx", map[string]any{"target": e.target, "via": e.relay, "op": op, "offset": offset, "wire_bytes": len(wire), "attempt": attempt, "fast": e.fast})
		deadline := e.clock.Now().Add(timeout)
		for e.clock.Now().Before(deadline) {
			if err = e.checkPause(); err != nil {
				return zero, err
			}
			line, readErr := e.bridge.line()
			if readErr != nil {
				return zero, readErr
			}
			if strings.HasPrefix(line, "TXDONE ") {
				ok := line == "TXDONE 0"
				e.emit("rf_tx_done", map[string]any{"op": op, "offset": offset, "wire_bytes": len(wire), "attempt": attempt, "fast": e.fast, "ok": ok})
				if !ok {
					if err = e.transmitterRefused(&refusedSince, op, offset); err != nil {
						return zero, err
					}
					attempt-- // nothing was transmitted: not an attempt
					continue attempts
				}
				continue
			}
			if !strings.HasPrefix(line, "RX ") {
				continue
			}
			raw, decErr := hex.DecodeString(strings.TrimPrefix(line, "RX "))
			if decErr != nil {
				continue
			}
			if e.relay != "" {
				raw, decErr = unwrapRoute(e.routeKey, e.relay, raw)
				if decErr != nil {
					continue
				}
			}
			r, decErr := decodeReply(e.key, e.source, e.target, raw)
			if decErr != nil || r.Op != op || r.Offset != offset || (op != opHello && r.Nonce != e.nonce) {
				continue
			}
			e.emit("rf_reply", map[string]any{"target": e.target, "via": e.relay, "op": op, "offset": offset, "status": r.Status, "written": r.Written, "nonce": hex.EncodeToString(r.Nonce[:]), "bitmap": r.Bitmap, "has_bitmap": r.HasBitmap})
			if r.Status != 0 {
				e.emit("protocol_rejected", map[string]any{"op": op, "status": r.Status, "offset": offset, "payload_bytes": len(payload)})
				return zero, &protocolError{Op: op, Status: r.Status, Offset: offset, Written: r.Written}
			}
			if op == opHello {
				e.nonce = r.Nonce
			}
			return r, nil
		}
		e.retries++
		e.emit("retry", map[string]any{"op": op, "offset": offset, "attempt": attempt})
	}
	return zero, fmt.Errorf("%w: op=%d offset=%d", errRadioTimeout, op, offset)
}

// transmitterPatience is how long this engine waits for a controller that
// refuses to transmit: a power amplifier that is too hot needs minutes to cool.
const transmitterPatience = 5 * time.Minute

// transmitterRefused waits before the same frame is given to the controller
// again. The stations may have closed their sessions by then: the exchange that
// follows finds out, and recovers as from any lost link.
func (e *nativeEngine) transmitterRefused(since *time.Time, op byte, offset uint32) error {
	now := e.clock.Now()
	if since.IsZero() {
		*since = now
		e.emit("controller_tx_refused", map[string]any{"op": op, "offset": offset, "patience_seconds": transmitterPatience.Seconds()})
	}
	if now.Sub(*since) >= transmitterPatience {
		return errors.New("controller radio transmission failed: the USB controller refused to transmit for five minutes")
	}
	return e.wait(5 * time.Second)
}

// endSession closes the station's session with ABORT. The station answers once,
// then ignores the closed session: when that answer is lost, repeating ABORT
// can never succeed. A station that missed every request closes its session by
// itself after 60 s without a command, so the next HELLO is valid either way.
func (e *nativeEngine) endSession() error {
	end := e.clock.Now().Add(65 * time.Second)
	_, err := e.request(opAbort, 0, nil, 0, 3)
	if !errors.Is(err, errRadioTimeout) {
		return err
	}
	e.emit("session_end_unconfirmed", nil)
	for e.clock.Now().Before(end) {
		if err = e.checkPause(); err != nil {
			return err
		}
		if err = e.maintainRendezvous(); err != nil {
			return err
		}
		e.clock.Sleep(100 * time.Millisecond)
	}
	return nil
}

// helloAttempts bounds the opening of a session on the service profile. The
// APRS traffic of that channel can hide the order, its relayed copy or the
// answer: three requests were not always enough on a busy evening.
const helloAttempts = 6

// hello opens a session, with a new counter for each request. When only the
// answer was lost, the station holds a session that nobody uses: it answers
// BUSY until that session expires, 60 s after it opened, and repeating the old
// request does not prolong it. Asking again then opens a session that lasts.
func (e *nativeEngine) hello(attempts int) (radioReply, error) {
	var busySince time.Time
	for {
		r, err := e.helloOnce(1)
		var refused *protocolError
		if errors.As(err, &refused) && refused.Status == statusBusy {
			if busySince.IsZero() {
				busySince = e.clock.Now()
			}
			if e.clock.Now().Sub(busySince) > 70*time.Second {
				return r, err
			}
			if err = e.wait(2 * time.Second); err != nil {
				return radioReply{}, err
			}
			continue
		}
		busySince = time.Time{}
		if attempts--; attempts <= 0 || !errors.Is(err, errRadioTimeout) {
			return r, err
		}
	}
}

// activate restarts the station on the candidate and opens a session there.
// Its 180-second rollback timer runs from the restart, so a missing answer is
// not asked for again blindly: a station that restarted opens a new session,
// and one that never got the order still holds the current one.
func (e *nativeEngine) activate(transferred uint32) (radioReply, error) {
	for attempt := 1; ; attempt++ {
		_, err := e.request(opWindowActivate, transferred, nil, e.normalTimeout, 1)
		if err != nil && !errors.Is(err, errRadioTimeout) {
			return radioReply{}, err
		}
		if err == nil || attempt == 3 {
			break
		}
		e.emit("activation_ack_missing", nil)
		r, err := e.helloOnce(1)
		if err == nil {
			return r, nil
		}
		var refused *protocolError
		if errors.As(err, &refused) && refused.Status == statusBusy {
			continue
		}
		if !errors.Is(err, errRadioTimeout) {
			return r, err
		}
		break
	}
	e.clock.Sleep(5 * time.Second)
	return e.hello(80)
}
func (e *nativeEngine) helloOnce(attempts int) (radioReply, error) {
	previous := uint64(0)
	b, err := os.ReadFile(e.counterFile)
	if err == nil {
		previous, err = strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
		if err != nil {
			return radioReply{}, fmt.Errorf("invalid saved OTA counter: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return radioReply{}, err
	}
	next := uint64(e.clock.Now().Unix())
	if next <= previous {
		next = previous + 1
	}
	if next == 0 || next > math.MaxUint32 {
		return radioReply{}, errors.New("OTA counter exhausted")
	}
	// write() fsyncs the file before atomic rename. Reserve before any radio TX.
	if err = write(e.counterFile, []byte(strconv.FormatUint(next, 10)+"\n")); err != nil {
		return radioReply{}, err
	}
	r, err := e.request(opHello, uint32(next), nil, e.normalTimeout, attempts)
	var refused *protocolError
	if errors.As(err, &refused) && refused.Status == statusStaleCounter && uint64(refused.Written) >= next && refused.Written < math.MaxUint32 {
		// The station has seen a higher counter, from another computer or an
		// earlier clock. Its signed answer gives it: continue from there.
		e.emit("counter_resynchronised", map[string]any{"target": e.target, "sent": next, "station": refused.Written})
		next = uint64(refused.Written) + 1
		if err = write(e.counterFile, []byte(strconv.FormatUint(next, 10)+"\n")); err != nil {
			return radioReply{}, err
		}
		r, err = e.request(opHello, uint32(next), nil, e.normalTimeout, attempts)
	}
	if err == nil {
		e.emit("hello", map[string]any{"target": e.target, "counter": next, "nonce": hex.EncodeToString(r.Nonce[:]), "reply": r.Proof, "written": r.Written})
	}
	return r, err
}
func (e *nativeEngine) configureProfiles() error {
	for i, p := range []Profile{e.normal, e.transfer} {
		command := fmt.Sprintf("PROFILEDEF %d %d %d %d %d %d", i, p.Frequency, p.Bandwidth, p.SF, p.CR, p.Power)
		if err := e.bridge.command(command, fmt.Sprintf("PROFILEDEF %d OK", i), 4*time.Second, time.Second); err != nil {
			if p.SF < 7 {
				return fmt.Errorf("controller could not configure SF%d; SF5/SF6 require an SX126x USB radio: %w", p.SF, err)
			}
			return err
		}
	}
	e.normalTimeout = max(12*time.Second, 4*e.normal.airtime(255)+5*time.Second)
	// Every additional relay repeats each request and each answer once more.
	extra := time.Duration(len(e.chain))
	if e.relay != "" {
		e.normalTimeout = max(35*time.Second, e.normalTimeout)
	}
	if extra > 0 {
		// A repeated request must reach the station before its idle session
		// expires (60 s), or a lost answer can never be asked for again. Control
		// requests and answers are at most 112 and 146 bytes long.
		round := (extra + 2) * (e.normal.airtime(112) + e.normal.airtime(146))
		e.normalTimeout = min(55*time.Second, max(35*time.Second, round+15*time.Second))
	}
	burst := 32 * (e.transfer.airtime(208) + 20*time.Millisecond)
	e.windowTimeout = 20 * time.Second
	e.queryTimeout, e.queryAttempts = directQuery(e.transfer)
	if e.relay != "" {
		// Each relay forwards the whole page from its cache before querying.
		e.windowTimeout = max(e.windowTimeout, (4+2*extra)*burst+(4+2*extra)*e.transfer.airtime(255)+5*time.Second)
		e.queryTimeout, e.queryAttempts = e.windowTimeout, 2
	}
	e.emit("radio_profiles_configured", map[string]any{"normal": e.normal, "transfer": e.transfer})
	return e.bridgeProfile(false)
}

// directQuery gives how long to wait for a page bitmap from a station heard
// directly, and how many times to ask. The station answers within a fraction of
// a second, so a missing answer is a lost frame, not a lost link: ask again
// soon and often, within the 40 s that two 20 s waits took. The station leaves
// the transfer profile after 60 s without a frame.
func directQuery(p Profile) (time.Duration, int) {
	timeout := min(20*time.Second, max(3*time.Second, 2*p.airtime(255)+2*time.Second))
	return timeout, min(8, int(40*time.Second/timeout))
}

func (e *nativeEngine) bridgeProfile(fast bool) error {
	index := 0
	if fast {
		index = 1
	}
	timeout := 3 * time.Second
	// WATCH may be finishing an ordinary APRS transmission.
	if e.watching {
		timeout = max(timeout, e.normal.airtime(255)+3*time.Second)
	}
	if err := e.bridge.command(fmt.Sprintf("PROFILE %d", index), fmt.Sprintf("PROFILE %d OK", index), timeout, 500*time.Millisecond); err != nil {
		return err
	}
	e.watching = false
	e.fast = fast
	e.responseTimeout = e.normalTimeout
	if fast {
		e.responseTimeout = max(2*time.Second, 4*e.transfer.airtime(255)+2*time.Second) +
			time.Duration(len(e.chain))*(2*e.transfer.airtime(255)+time.Second)
	}
	return nil
}

// enterFast moves the station, and the relays on the way, to the transfer
// profile. A round that fails leaves them on either profile, for 60 s at most:
// wait on the normal one, open a new session and ask again.
func (e *nativeEngine) enterFast() error {
	for round := 1; ; round++ {
		err := e.enterFastOnce()
		if err == nil || !errors.Is(err, errRadioTimeout) || round == linkRounds || e.rendezvousRelay != nil {
			return err
		}
		if err = e.reopenSession(); err != nil {
			return err
		}
	}
}

// linkRounds bounds the attempts to bring the stations to the transfer profile.
const linkRounds = 3

func (e *nativeEngine) enterFastOnce() error {
	e.lease = 60 * time.Second
	if 2*e.normal.airtime(255)+5*time.Second >= e.lease || e.transfer.airtime(255)+5*time.Second >= e.lease {
		return errors.New("radio profile is too slow for its lease")
	}
	if e.relay != "" && 32*(e.transfer.airtime(208)+20*time.Millisecond)+5*time.Second >= e.lease {
		return errors.New("page burst exceeds radio profile lease")
	}
	attempts := 8
	if _, err := e.request(opPrepare, 0, e.fastPayload(), e.normalTimeout, 1); err != nil {
		if !errors.Is(err, errRadioTimeout) {
			return err
		}
		// When only the answer was lost, the station is on the transfer
		// profile and does not hear a repeated request: look for it there.
		e.emit("prepare_ack_missing", nil)
		attempts = 3
	}
	if err := e.bridgeProfile(true); err != nil {
		return err
	}
	e.clock.Sleep(2200 * time.Millisecond)
	if _, err := e.request(opStatus, 0, nil, 0, attempts); err != nil {
		return err
	}
	e.emit("fast_profile_confirmed", map[string]any{"lease_seconds": 60})
	return nil
}

// reopenSession waits on the normal profile until every station has left the
// transfer profile and closed its session, then opens a new one.
func (e *nativeEngine) reopenSession() error {
	if err := e.bridgeProfile(false); err != nil {
		return err
	}
	e.emit("waiting_for_profile_recovery", map[string]any{"seconds": 65})
	if err := e.wait(65 * time.Second); err != nil {
		return err
	}
	return e.openSession()
}

// openSession opens a session and selects the image depot slot of this update
// again: a new session addresses the application slot.
func (e *nativeEngine) openSession() error {
	if _, err := e.hello(helloAttempts); err != nil {
		return err
	}
	if !e.depotSelected {
		return nil
	}
	_, err := e.request(opDepotSelect, 0, []byte{byte(e.depotSlot)}, 0, 8)
	return err
}

// reopenImage finds the complete image again in a new session, which has
// forgotten its manifest although every page is in flash.
func (e *nativeEngine) reopenImage() (radioReply, error) {
	if err := e.sendSignedManifest(); err != nil {
		return radioReply{}, err
	}
	timeout := max(12*time.Second, e.responseTimeout)
	r, err := e.request(opWindowStart, 0, e.windowManifest, timeout, 4)
	if err != nil {
		return radioReply{}, err
	}
	if r.Written != e.transferred {
		return radioReply{}, fmt.Errorf("the station holds %d of %d bytes; resume to continue", r.Written, e.transferred)
	}
	if r, err = e.request(opWindowFinish, e.transferred, nil, timeout, 4); err == nil {
		e.emit("image_reopened", map[string]any{"written": r.Written})
	}
	return r, err
}

// fastPayload asks for the transfer profile under a 60-second activity lease.
func (e *nativeEngine) fastPayload() []byte {
	payload := make([]byte, 14)
	payload[0] = 2
	binary.BigEndian.PutUint16(payload[1:3], 60)
	p := e.transfer
	binary.BigEndian.PutUint32(payload[3:7], p.Frequency)
	binary.BigEndian.PutUint32(payload[7:11], p.Bandwidth)
	payload[11] = byte(p.SF)
	payload[12] = byte(p.CR)
	payload[13] = byte(int8(p.Power))
	return payload
}

// returnNormal brings the station back to its normal profile. It reports
// whether a new session was needed, which has forgotten the image.
func (e *nativeEngine) returnNormal() (reopened bool, err error) {
	_, err = e.request(opReturn, 0, nil, 0, 3)
	missing := errors.Is(err, errRadioTimeout)
	if err != nil && !missing {
		return false, err
	}
	if missing {
		e.emit("return_ack_missing", nil)
	}
	if err = e.bridgeProfile(false); err != nil {
		return false, err
	}
	e.clock.Sleep(800 * time.Millisecond)
	attempts := 4
	if missing {
		// The station leaves the transfer profile right after its answer: when
		// only that answer was lost, its session continues here.
		attempts = 1
	}
	_, err = e.request(opStatus, 0, nil, 0, attempts)
	if errors.Is(err, errRadioTimeout) {
		if err = e.reopenSession(); err == nil {
			reopened = true
			_, err = e.request(opStatus, 0, nil, 0, 4)
		}
	}
	if err != nil {
		return reopened, err
	}
	e.emit("normal_profile_confirmed", nil)
	return reopened, nil
}
func (e *nativeEngine) recover() error {
	if e.rendezvousRelay != nil {
		return e.recoverRendezvous()
	}
	if err := e.reopenSession(); err != nil {
		return err
	}
	return e.enterFast()
}
func (e *nativeEngine) sendBlock(offset uint32, payload []byte) error {
	if err := e.maintainRendezvous(); err != nil {
		return err
	}
	raw, err := e.wire(opWindowData, offset, payload)
	if err != nil {
		return err
	}
	return e.sendRaw(opWindowData, offset, raw)
}

var errTransmitterRefused = errors.New("bridge burst transmission failed")

// sendRaw transmits one unacknowledged frame, again if the controller refuses it.
func (e *nativeEngine) sendRaw(op byte, offset uint32, raw []byte) error {
	var refusedSince time.Time
	for {
		err := e.sendRawOnce(op, offset, raw)
		if !errors.Is(err, errTransmitterRefused) {
			return err
		}
		if err = e.transmitterRefused(&refusedSince, op, offset); err != nil {
			return err
		}
	}
}

// sendRawOnce transmits one unacknowledged frame and waits for the radio to finish.
func (e *nativeEngine) sendRawOnce(op byte, offset uint32, raw []byte) error {
	err := e.checkPause()
	if err != nil {
		return err
	}
	if err = e.bridge.write("TX " + hex.EncodeToString(raw) + "\n"); err != nil {
		return err
	}
	e.emit("rf_tx", map[string]any{"op": op, "offset": offset, "wire_bytes": len(raw), "attempt": 1, "fast": e.fast})
	allowance := max(5*time.Second, e.transfer.airtime(255)+2*time.Second)
	end := e.clock.Now().Add(allowance)
	for e.clock.Now().Before(end) {
		if err = e.checkPause(); err != nil {
			return err
		}
		line, err := e.bridge.line()
		if err != nil {
			return err
		}
		if line == "TXDONE 0" {
			e.emit("rf_tx_done", map[string]any{"op": op, "offset": offset, "ok": true})
			e.clock.Sleep(5 * time.Millisecond)
			return nil
		}
		if strings.HasPrefix(line, "TXDONE ") || strings.HasPrefix(line, "ERROR") {
			return errTransmitterRefused
		}
	}
	e.emit("bridge_tx_timeout", map[string]any{"op": op, "offset": offset, "seconds": allowance.Seconds(), "partial_bytes": len(e.bridge.buffer), "message": "No TXDONE confirmation received from the USB controller"})
	return fmt.Errorf("%w: USB controller TXDONE confirmation missing for firmware block at offset %d", errRadioTimeout, offset)
}

// startUncompressed asks again without compression. The refusal of the first
// manifest may still arrive once more, through a relay: it answers the same
// order, so the station has refused this one only when it says so repeatedly.
func (e *nativeEngine) startUncompressed(manifest []byte, refusal byte) (r radioReply, err error) {
	for attempt := 1; ; attempt++ {
		if err = e.sendSignedManifest(); err != nil {
			return r, err
		}
		r, err = e.request(opWindowStart, 0, manifest, 12*time.Second, 16)
		var refused *protocolError
		if attempt == 3 || !errors.As(err, &refused) || refused.Status != refusal {
			return r, err
		}
	}
}
func (e *nativeEngine) transferImage(image []byte, sha [32]byte) (radioReply, error) {
	manifest := make([]byte, 40)
	binary.BigEndian.PutUint32(manifest[:4], uint32(len(image)))
	copy(manifest[4:36], sha[:])
	binary.BigEndian.PutUint32(manifest[36:], e.boardID)
	if e.patch != nil {
		// 128-byte blocks, coding 2: a patch; the size and SHA-256 of the image
		// it rebuilds come from the signed manifest.
		binary.BigEndian.PutUint32(manifest[:4], uint32(len(e.patch)))
		manifest = append(manifest, 0, 128, 2)
		manifest = binary.BigEndian.AppendUint32(manifest, uint32(len(image)))
		image = e.patch
	}
	plain, plainManifest := image, manifest
	compressed := e.patch == nil
	if compressed {
		container, err := deflatePages(image)
		if err != nil {
			return radioReply{}, err
		}
		if compressed = len(container) < len(image); compressed {
			manifest, image = compressedManifest(manifest, uint32(len(container))), container
		}
	}
	if err := e.sendSignedManifest(); err != nil {
		return radioReply{}, err
	}
	initial, err := e.request(opWindowStart, 0, manifest, 12*time.Second, 16)
	var refused *protocolError
	if compressed && refusesCompression(err) {
		errors.As(err, &refused)
		image, manifest, compressed = plain, plainManifest, false
		e.emit("compression_refused", map[string]any{"status": refused.Status})
		initial, err = e.startUncompressed(manifest, refused.Status)
	}
	if err != nil {
		return radioReply{}, err
	}
	position := initial.Written
	total := uint32(len(image))
	if position > total || (position != total && position%4096 != 0) {
		return radioReply{}, errors.New("invalid durable receiver offset")
	}
	e.windowManifest = manifest
	if e.transferred = total; compressed {
		e.emit("compressed", map[string]any{"image_bytes": len(plain), "container_bytes": total})
	}
	e.emit("durable_progress", map[string]any{"written": position, "total": total})
	started := e.clock.Now()
	startOffset := position
	repairs, recoveries := 0, 0
	unconfirmed := false // the previous block got no TXDONE
	for position < total {
		length := min(uint32(4096), total-position)
		count := (length + 127) / 128
		mask := uint32((uint64(1) << count) - 1)
		missing := mask
		committed := false
		var pageErr error
		for attempt := 0; attempt < 16; attempt++ {
			for index := uint32(0); index < count; index++ {
				if missing&(1<<index) == 0 {
					continue
				}
				offset := position + index*128
				if pageErr = e.sendBlock(offset, image[offset:min(offset+128, position+length)]); pageErr == nil {
					unconfirmed = false
					continue
				}
				// One missing TXDONE is a local USB fault, not a lost radio link:
				// the page bitmap tells whether this block must be sent again.
				if !errors.Is(pageErr, errRadioTimeout) || unconfirmed {
					break
				}
				unconfirmed, pageErr = true, nil
				e.emit("block_unconfirmed", map[string]any{"offset": offset})
			}
			if pageErr != nil {
				break
			}
			query := make([]byte, 4)
			binary.BigEndian.PutUint32(query, mask)
			var reply radioReply
			reply, pageErr = e.request(opWindowQuery, position, query, e.queryTimeout, e.queryAttempts)
			if pageErr != nil {
				break
			}
			if !reply.HasBitmap || reply.Bitmap & ^mask != 0 || reply.Written > total {
				return radioReply{}, errors.New("invalid page bitmap")
			}
			if reply.Bitmap == mask && reply.Written == position+length {
				committed = true
				break
			}
			missing = mask & ^reply.Bitmap
			if missing == 0 {
				return radioReply{}, errors.New("complete bitmap without durable commit")
			}
			repairs += bits.OnesCount32(missing)
			e.emit("repair_page", map[string]any{"offset": position, "missing": missing, "attempt": attempt + 1})
		}
		if pageErr != nil {
			if !errors.Is(pageErr, errRadioTimeout) {
				return radioReply{}, pageErr
			}
			recoveries++
			if recoveries > 5 {
				return radioReply{}, pageErr
			}
			unconfirmed = false
			e.emit("link_lost", map[string]any{"durable": position, "recovery": recoveries})
			if err = e.recover(); err != nil {
				return radioReply{}, err
			}
			// The new session addresses the application slot again.
			if e.depotSlot >= 0 {
				if _, err = e.request(opDepotSelect, 0, []byte{byte(e.depotSlot)}, 0, 8); err != nil {
					return radioReply{}, err
				}
			}
			if err = e.sendSignedManifest(); err != nil {
				return radioReply{}, err
			}
			restored, err := e.request(opWindowStart, 0, manifest, 12*time.Second, 16)
			if err != nil {
				return radioReply{}, err
			}
			resumed := restored.Written
			// A page record may span two transport pages: after a reset the
			// station asks again for the page that holds its beginning.
			earliest := position
			if compressed {
				earliest -= min(position, 2*4096)
			}
			if resumed < earliest || resumed > position+length || (resumed != total && resumed%4096 != 0) {
				return radioReply{}, errors.New("unexpected durable offset after link recovery")
			}
			position = resumed
			e.emit("link_recovered", map[string]any{"written": position})
			continue
		}
		if !committed {
			return radioReply{}, errors.New("page repair attempts exhausted")
		}
		position += length
		e.emit("page_committed", map[string]any{"written": position, "total": total})
	}
	result, err := e.request(opWindowFinish, total, nil, 12*time.Second, 16)
	if err != nil {
		return radioReply{}, err
	}
	if result.Written != total {
		return radioReply{}, errors.New("incomplete finished image")
	}
	e.emit("verified", map[string]any{"elapsed_s": e.clock.Now().Sub(started).Seconds(), "start_offset": startOffset, "repairs": repairs, "retries": e.retries, "reply": result.Proof})
	return result, nil
}

// applyPatch has the station rebuild the image, which it does in short steps
// while still answering. The first request starts it; the same request then
// reports the progress, so a lost answer changes nothing.
func (e *nativeEngine) applyPatch(imageBytes uint32) error {
	started := e.clock.Now()
	last := uint32(0)
	for {
		r, err := e.request(opDeltaApply, uint32(len(e.patch)), nil, max(12*time.Second, e.responseTimeout), 8)
		var refused *protocolError
		if errors.As(err, &refused) {
			switch refused.Status {
			case 4:
				return errors.New("the station could not rebuild the signed image from the patch; nothing was activated. Use the complete image")
			case 5:
				return errors.New("the station keeps another interrupted update in its inactive slot: discard it to continue")
			}
		}
		if err != nil {
			return err
		}
		if !r.HasApply || r.ApplyBytes > imageBytes {
			return errors.New("invalid patch progress")
		}
		switch r.ApplyState {
		case applyDone:
			e.emit("delta_applied", map[string]any{"bytes": imageBytes, "elapsed_s": e.clock.Now().Sub(started).Seconds()})
			return nil
		case applyRunning:
			if r.ApplyBytes != last {
				last = r.ApplyBytes
				e.emit("delta_progress", map[string]any{"written": last, "total": imageBytes})
			}
		default:
			return errors.New("the station stopped rebuilding the image; nothing was activated")
		}
		if e.clock.Now().Sub(started) > 10*time.Minute {
			return errors.New("the station did not finish rebuilding the image; nothing was activated")
		}
		if err = e.wait(2 * time.Second); err != nil {
			return err
		}
	}
}

// controllerServiceWait covers a controller sending its telemetry description,
// beacon and queued SF12 traffic without reading its console.
const controllerServiceWait = 45 * time.Second

func (e *nativeEngine) close() error {
	e.closing = true
	var restoreErr error
	if e.fast {
		_, restoreErr = e.returnNormal()
		if restoreErr != nil {
			_ = e.bridgeProfile(false)
		}
	}
	if e.rendezvousRelay != nil {
		restoreErr = errors.Join(restoreErr, e.finishRendezvous())
	}
	offTimeout := 2 * time.Second
	if e.watching {
		// A failure report can arrive just before an ordinary APRS transmission.
		offTimeout += e.normal.airtime(255)
	}
	// The firmware UART keeps the transfer baud after BRIDGE OFF. Restore its
	// console first: once the bridge closes, the controller sends its overdue
	// beacon and telemetry, which can hold the console for over 20 seconds.
	// While watching, that service already runs, so allow for it here.
	baudTimeout := 5 * time.Second
	if e.watching {
		baudTimeout = controllerServiceWait
	}
	baudErr := e.bridge.command("OTABRIDGE 115200", "OTABRIDGE OK", baudTimeout, time.Second)
	if baudErr == nil {
		baudErr = e.bridge.port.SetMode(&serial.Mode{BaudRate: 115200, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit})
	}
	if baudErr == nil {
		e.clock.Sleep(100 * time.Millisecond)
	}
	// Always restore the radio, even when the console speed is not confirmed.
	offErr := e.bridge.command("BRIDGE OFF", "BRIDGE OFF OK", offTimeout, 500*time.Millisecond)
	if baudErr != nil && errors.Is(offErr, errRadioTimeout) {
		// The controller may have changed speed and only its answer was lost.
		if e.bridge.port.SetMode(&serial.Mode{BaudRate: 115200, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit}) == nil {
			offErr = e.bridge.command("BRIDGE OFF", "BRIDGE OFF OK", offTimeout, 500*time.Millisecond)
			if offErr == nil {
				baudErr = nil
			}
		}
	}
	var profileErr error
	if offErr == nil && e.targetNormal != nil && *e.targetNormal != e.savedNormal {
		// The controller resumes its own station duties as soon as the bridge
		// closes; a queued SF12 transmission can hold its console for seconds.
		profileErr = e.bridge.command("RADIOPROFILE", profileLine("RADIOPROFILE", e.savedNormal), controllerServiceWait, time.Second)
	}
	closeErr := e.bridge.port.Close()
	offErr = errors.Join(offErr, baudErr, profileErr)
	if offErr == nil {
		e.emit("controller_service_restored", nil)
	}
	if restoreErr != nil || offErr != nil {
		e.emit("restoration_unconfirmed", nil)
		return errors.Join(restoreErr, offErr, closeErr)
	}
	return closeErr
}
func requireBoot(r radioReply, what string) (*BootProof, error) {
	if r.Proof == nil || r.Proof.Pending == nil || r.Proof.Running == 0 || r.Proof.Boot == 0 {
		return nil, fmt.Errorf("missing boot proof: %s", what)
	}
	return r.Proof, nil
}
func (e *nativeEngine) offline(event string) error {
	r, err := e.request(opNetwork, 0, nil, 0, 16)
	if err != nil {
		return err
	}
	if !r.HasNetwork || r.WiFiMode != 0 || r.Connected || r.ActiveInterface {
		return errors.New("target is not offline")
	}
	e.emit(event, map[string]any{"wifi_mode": r.WiFiMode, "connected": r.Connected, "active_interface": r.ActiveInterface})
	return nil
}
func (m Manifest) checkRunningBase(p *BootProof) error {
	if !m.Delta || m.BaseSHA256 == ([32]byte{}) {
		return errors.New("delta base missing from signed manifest")
	}
	if p == nil || p.Pending == nil || *p.Pending || p.Running == 0 || p.Running != p.Boot {
		return errors.New("delta base requires a confirmed, stable running partition")
	}
	digest, err := hex.DecodeString(p.ImageSHA)
	if err != nil || len(digest) != 32 || [32]byte(digest) == ([32]byte{}) {
		return errors.New("delta base unavailable: HELLO returned no valid running SHA-256")
	}
	if [32]byte(digest) != m.BaseSHA256 {
		return errors.New("delta base mismatch: the running image differs from the signed base. Use the complete image")
	}
	return nil
}

func (e *nativeEngine) update(image []byte, opts Options) error {
	delta := e.preparation.delta
	if delta != nil && (!e.preflightOnly || !e.prepareRouting || e.depotSlot >= 0 || e.serveFrom != "" || opts.ReplaceExisting || e.signedManifest != nil || !delta.matchesCandidate(image, e.boardID, opts.ExpectedVersion)) {
		return errors.New("delta manifests are for preparation checks only and must match the candidate")
	}
	if err := e.configureProfiles(); err != nil {
		e.emit("route_preparation_failed", map[string]any{"message": "Controller radio profile could not be configured. No firmware blocks were sent. " + err.Error()})
		return err
	}
	if e.prepareRouting {
		if err := e.prepareRoute(); err != nil {
			message := "Could not prepare the selected radio route. No firmware blocks were sent. Check the saved radio profiles, RF recipients and control credentials; command details are retained on the Graywolf host."
			if e.targetNormal != nil && *e.targetNormal != e.savedNormal {
				message = "Could not establish the temporary radio rendezvous. No firmware blocks were sent. Different service profiles require coordination firmware v1 on all three devices. Check the profiles and retained command details on the Graywolf host."
			}
			if e.transfer.SF < 7 {
				message = fmt.Sprintf("Could not prepare the SF%d transfer route. No firmware blocks were sent. %v", e.transfer.SF, err)
			}
			e.emit("route_preparation_failed", map[string]any{"message": message})
			return err
		}
	}
	attempts := 80
	if e.prepareRouting {
		attempts = helloAttempts
	}
	beforeReply, err := e.hello(attempts)
	if err != nil {
		if e.prepareRouting {
			e.emit("route_preparation_failed", map[string]any{"message": "The end-to-end HMAC route check failed. No firmware blocks were sent. Check the route key, selected identities and common normal radio profile; no new key has been generated."})
		}
		return err
	}
	before, err := requireBoot(beforeReply, "initial")
	if err != nil {
		return err
	}
	if *before.Pending {
		return errors.New("target already has an unconfirmed candidate")
	}
	if e.rendezvousRelay != nil {
		if err := e.verifyTargetService(); err != nil {
			return err
		}
	}
	if e.prepareRouting {
		e.emit("route_authenticated", map[string]any{"reply": before, "written": beforeReply.Written})
	}
	if (e.depotSlot < 0 || e.patch != nil) && olderVersion(opts.ExpectedVersion, before.Version) {
		if !opts.AllowOlder {
			return fmt.Errorf("the station already runs %s, newer than %s: tick \"Install an older version\" to go back", before.Version, opts.ExpectedVersion)
		}
		e.older = true
		e.emit("older_version_accepted", map[string]any{"running": before.Version, "version": opts.ExpectedVersion})
	}
	if e.preflightOnly {
		if delta != nil {
			if err := delta.checkRunningBase(before); err != nil {
				return errors.Join(err, e.releasePreflight())
			}
			e.emit("delta_base_verified", map[string]any{"image_sha": before.ImageSHA})
		}
		// Firmware without an image depot does not answer, or refuses the
		// operation; neither affects the preparation check.
		if r, err := e.request(opDepotStatus, depotContainers, nil, 0, 2); err == nil && r.Depot != nil {
			e.emit("depot_status", map[string]any{"depot": r.Depot})
		}
		if err := e.releasePreflight(); err != nil {
			return err
		}
		e.emit("preflight_verified", map[string]any{"reply": before})
		return nil
	}

	if opts.ReplaceExisting {
		if err = e.endSession(); err != nil {
			return err
		}
		e.emit("previous_candidate_discarded", nil)
		beforeReply, err = e.hello(80)
		if err != nil {
			return err
		}
		before, err = requireBoot(beforeReply, "after explicit discard")
		if err != nil {
			return err
		}
		if *before.Pending || beforeReply.Written != 0 {
			return errors.New("candidate discard not confirmed")
		}
	}
	if opts.RequireOffline {
		if err = e.offline("offline_before_update"); err != nil {
			return err
		}
	}
	if e.patch != nil {
		if err = e.patchBase.checkRunningBase(before); err != nil {
			return err
		}
		room, err := e.request(opDeltaStatus, 0, nil, e.normalTimeout, 8)
		var refused *protocolError
		if errors.As(err, &refused) && (refused.Status == 1 || refused.Status == 2) || err == nil && room.PatchRoom == 0 {
			return errors.New("this station cannot receive a patch (older firmware, or no patch area in its partition table): use the complete image")
		}
		if err != nil {
			return err
		}
		if uint32(len(e.patch)) > room.PatchRoom {
			return fmt.Errorf("the patch (%d bytes) exceeds the %d bytes this station can hold: use the complete image", len(e.patch), room.PatchRoom)
		}
		e.emit("delta_ready", map[string]any{"patch_bytes": len(e.patch), "room": room.PatchRoom, "base_sha": before.ImageSHA})
	}
	if e.depotSlot >= 0 {
		// The next manifest goes to the depot slot; the image is never installed.
		selector := byte(e.depotSlot)
		if e.discardDepot {
			selector |= 0x80
		}
		if _, err = e.request(opDepotSelect, 0, []byte{selector}, e.normalTimeout, 8); err != nil {
			var refused *protocolError
			if errors.As(err, &refused) && refused.Status == 2 {
				return errors.New("this station has no image depot (8 MB boards only, firmware with depot support)")
			}
			return err
		}
		e.depotSelected = true
		e.emit("depot_selected", map[string]any{"slot": e.depotSlot + 1})
	}
	sha := sha256.Sum256(image)
	shaText := hex.EncodeToString(sha[:])
	var verified radioReply
	if e.serveFrom != "" {
		e.emit("image", map[string]any{"bytes": len(image), "sha256": shaText, "board_id": e.boardID, "initial": before, "served_by": e.serveFrom})
		if verified, err = e.serveImage(image, sha); err != nil {
			return err
		}
	} else {
		if err = e.enterFast(); err != nil {
			return err
		}
		e.emit("image", map[string]any{"bytes": len(image), "sha256": shaText, "board_id": e.boardID, "initial": before})
		if verified, err = e.transferImage(image, sha); err != nil {
			var refused *protocolError
			if e.patch != nil && errors.As(err, &refused) && (refused.Status == 5 || refused.Status == 9) {
				return errors.New(patchStorageOccupied)
			}
			return err
		}
	}
	proof, err := requireBoot(verified, "image verification")
	if err != nil {
		return err
	}
	if proof.Running != before.Running || proof.Boot != before.Boot {
		return errors.New("boot partition changed before activation")
	}
	transferred := e.transferred
	if e.patch != nil {
		transferred = uint32(len(e.patch))
		e.emit("delta_stored", map[string]any{"slot": e.depotSlot + 1, "sha256": shaText, "bytes": len(e.patch)})
		if err = e.applyPatch(uint32(len(image))); err != nil {
			return err
		}
	}
	reopened := false
	if e.serveFrom == "" {
		if reopened, err = e.returnNormal(); err != nil {
			return err
		}
	}
	if e.depotSlot >= 0 && e.patch == nil {
		e.emit("depot_stored", map[string]any{"slot": e.depotSlot + 1, "sha256": shaText, "bytes": len(image), "board_id": e.boardID})
		return nil
	}
	if err = e.checkPause(); err != nil {
		return err
	}
	if reopened {
		if err = e.restoreCandidate(uint32(len(image))); err != nil {
			return err
		}
	}
	e.activationStarted = true
	var candidate *BootProof
	for attempt := 1; ; attempt++ {
		e.emit("activation_starting", nil)
		newReply, err := e.activate(transferred)
		if err != nil {
			return err
		}
		if candidate, err = requireBoot(newReply, "candidate"); err != nil {
			return err
		}
		if *candidate.Pending || candidate.Running != before.Running || attempt == 3 {
			break
		}
		// The order never reached the station, whose session ended meanwhile:
		// it still runs its firmware, and keeps the image.
		e.emit("activation_not_received", map[string]any{"attempt": attempt})
		if e.depotSelected {
			if _, err = e.request(opDepotSelect, 0, []byte{byte(e.depotSlot)}, 0, 8); err != nil {
				return err
			}
		}
		if err = e.restoreCandidate(uint32(len(image))); err != nil {
			return err
		}
	}
	validCandidate := func(p *BootProof) bool {
		return p != nil && p.Pending != nil && *p.Pending && p.Running != before.Running && p.Running == p.Boot && p.ImageSHA == shaText && p.Version == opts.ExpectedVersion
	}
	if !validCandidate(candidate) {
		if !*candidate.Pending && candidate.Running == before.Running {
			return errors.New("the station still runs its previous firmware after three activations: the new version did not start, or the order never arrived")
		}
		return errors.New("candidate boot proof does not match the expected firmware")
	}
	e.emit("boot_pending_confirmation", map[string]any{"reply": candidate})
	// The boot proof above already identifies the candidate. Confirm it first:
	// the target's own 180-second rollback timer is running. The target's
	// service profile is verified after confirmation, before success.
	if opts.ExerciseConfirmTimeout {
		e.emit("confirmation_withheld", nil)
		if err = e.wait(190 * time.Second); err != nil {
			return err
		}
		fallbackReply, err := e.hello(80)
		if err != nil {
			return err
		}
		fallback, err := requireBoot(fallbackReply, "rollback")
		if err != nil {
			return err
		}
		if *fallback.Pending || fallback.Running != before.Running || fallback.Boot != before.Boot || fallback.Version != before.Version {
			return errors.New("automatic rollback not established")
		}
		e.emit("confirmation_timeout_rollback", map[string]any{"reply": fallback})
		_, err = e.request(opReactivate, 0, sha[:], e.normalTimeout, 3)
		if err != nil && !errors.Is(err, errRadioTimeout) {
			return err
		}
		if err != nil {
			e.emit("reactivation_ack_missing", nil)
		}
		e.clock.Sleep(5 * time.Second)
		newReply, err := e.hello(80)
		if err != nil {
			return err
		}
		candidate, err = requireBoot(newReply, "reactivated candidate")
		if err != nil {
			return err
		}
		if !validCandidate(candidate) {
			return errors.New("reactivated candidate proof mismatch")
		}
		e.emit("boot_pending_confirmation", map[string]any{"reply": candidate})
	}
	for i := 0; i < 2; i++ {
		confirmed, err := e.confirm(sha[:])
		if err != nil {
			return err
		}
		p, err := requireBoot(confirmed, "confirmation")
		if err != nil {
			return err
		}
		if *p.Pending || p.Running != candidate.Running || p.Boot != candidate.Boot || p.Version != opts.ExpectedVersion || p.ImageSHA != shaText {
			return errors.New("confirmation proof mismatch")
		}
		if i == 1 {
			e.emit("radio_confirmed", map[string]any{"reply": p})
		}
	}
	if e.rendezvousRelay != nil {
		if err := e.verifyTargetService(); err != nil {
			return err
		}
	}
	if opts.RequireOffline {
		if err = e.offline("offline_after_update"); err != nil {
			return err
		}
	}
	// The image has been confirmed. This existing protocol closes the session
	// with ABORT; never use it for a non-destructive preflight.
	if err = e.endSession(); err != nil {
		return err
	}
	finalReply, err := e.hello(80)
	if err != nil {
		return err
	}
	final, err := requireBoot(finalReply, "fresh-session final readback")
	if err != nil {
		return err
	}
	if *final.Pending || final.Running != candidate.Running || final.Boot != candidate.Boot || final.Version != opts.ExpectedVersion || final.ImageSHA != shaText {
		return errors.New("fresh-session installation proof mismatch")
	}
	e.emit("post_install_verified", map[string]any{"reply": final})
	if e.rendezvousRelay != nil {
		if err := e.verifyTargetService(); err != nil {
			return err
		}
	}
	return e.endSession()
}

// confirm validates the running candidate. A station that restarts closes its
// session, and one that does not answer may only have been missed: HELLO tells
// them apart, as a station with an open session refuses another one.
func (e *nativeEngine) confirm(sha []byte) (r radioReply, err error) {
	for round := 1; round <= 5; round++ {
		r, err = e.request(opConfirm, 0, sha, 0, 3)
		if !errors.Is(err, errRadioTimeout) {
			return r, err
		}
		_, herr := e.helloOnce(1)
		var refused *protocolError
		if herr != nil && !errors.Is(herr, errRadioTimeout) && !(errors.As(herr, &refused) && refused.Status == statusBusy) {
			return r, herr
		}
	}
	return r, err
}

// restoreCandidate prepares the image for activation in a new session. A patch
// is applied again: the station knows the image it rebuilt until its session ends.
func (e *nativeEngine) restoreCandidate(imageBytes uint32) error {
	if _, err := e.reopenImage(); err != nil {
		return err
	}
	if e.patch == nil {
		return nil
	}
	return e.applyPatch(imageBytes)
}

// nativeRunner uses only the Go serial implementation already shipped in
// Graywolf. Its arguments are internal job parameters, never a subprocess.
func nativeRunner(args []string, out io.Writer) error {
	return runNative(args, out, openOTAPort, wallClock{})
}
func runNative(args []string, out io.Writer, open func(string) (otaPort, error), clock engineClock, preparation ...preparationConfig) (retErr error) {
	fs := flag.NewFlagSet("radio-ota", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var port, source, target, keyFile, routeFile, relayKeyFile, relay, counter, imagePath, logPath, pause, profilesPath, boardText string
	fs.StringVar(&relayKeyFile, "relay-key-file", "", "")
	var serveFrom, serveAddress, serveKeyFile, manifestPath string
	fs.StringVar(&manifestPath, "manifest", "", "")
	var patchPath string
	fs.StringVar(&patchPath, "delta-patch", "", "")
	depotSlot := -1
	fs.IntVar(&depotSlot, "depot-slot", -1, "")
	fs.StringVar(&serveFrom, "serve-from", "", "")
	fs.StringVar(&serveAddress, "serve-address", "", "")
	fs.StringVar(&serveKeyFile, "serve-key-file", "", "")
	for name, dst := range map[string]*string{"bridge": &port, "source": &source, "target": &target, "key-file": &keyFile, "route-key-file": &routeFile, "via": &relay, "counter-file": &counter, "image": &imagePath, "log": &logPath, "pause-file": &pause, "radio-profiles": &profilesPath, "board-id": &boardText} {
		fs.StringVar(dst, name, "", "")
	}
	var windowed, negotiate, prepareRouting, preflightOnly bool
	var recipient, relayRecipient, chainText string
	var block int
	var opts Options
	fs.BoolVar(&prepareRouting, "prepare-route", false, "")
	fs.BoolVar(&preflightOnly, "preflight-only", false, "")
	fs.StringVar(&recipient, "recipient", "", "")
	fs.StringVar(&relayRecipient, "relay-recipient", "", "")
	fs.StringVar(&chainText, "chain", "", "")
	fs.BoolVar(&windowed, "windowed", false, "")
	fs.BoolVar(&negotiate, "negotiate-profile", false, "")
	fs.IntVar(&block, "block-size", 0, "")
	fs.StringVar(&opts.ExpectedVersion, "expected-version", "", "")
	fs.BoolVar(&opts.ReplaceExisting, "replace-existing", false, "")
	fs.BoolVar(&opts.RequireOffline, "require-offline", false, "")
	fs.BoolVar(&opts.AllowOlder, "allow-older", false, "")
	fs.BoolVar(&opts.ExerciseConfirmTimeout, "exercise-confirm-timeout", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || !windowed || !negotiate || block != 128 {
		return errors.New("native OTA requires negotiated 128-byte window transfers")
	}
	if err := opts.Validate(); err != nil {
		return err
	}
	board, err := strconv.ParseUint(boardText, 0, 32)
	if err != nil || !knownBoardID(uint32(board)) {
		return errors.New("invalid target board ID")
	}
	loadKey := func(path string) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(key) != 32 {
			return nil, errors.New("invalid OTA key file")
		}
		return key, nil
	}
	key, err := loadKey(keyFile)
	if err != nil {
		return err
	}
	var routeKey []byte
	if relay != "" {
		routeKey, err = loadKey(routeFile)
		if err != nil {
			return err
		}
	}
	var profiles struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal"`
	}
	b, err := os.ReadFile(profilesPath)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &profiles); err != nil {
		return err
	}
	if !profiles.Normal.Valid() || !profiles.Transfer.Valid() {
		return errors.New("invalid radio profiles")
	}
	targetService := profiles.Normal
	if profiles.TargetNormal != nil {
		if !profiles.TargetNormal.Valid() {
			return errors.New("invalid target service radio profile")
		}
		targetService = *profiles.TargetNormal
	}
	if err := validateTargetProfiles(uint32(board), targetService, profiles.Transfer); err != nil {
		return err
	}
	chain, err := parseChain(chainText, source, target, relay)
	if err != nil {
		return err
	}
	if len(chain) > 0 && (relay == "" || !prepareRouting) {
		return errors.New("a relay chain requires a first relay and route preparation")
	}
	var relayKey []byte
	if profiles.TargetNormal != nil && *profiles.TargetNormal != profiles.Normal {
		if !profiles.TargetNormal.Valid() || relay == "" || !prepareRouting {
			return errors.New("different target service profile requires relay route preparation")
		}
		if len(chain) > 0 {
			return errors.New("different service profiles are coordinated through a single relay only")
		}
		relayKey, err = loadKey(relayKeyFile)
		if err != nil {
			return err
		}
	}
	var serveKey []byte
	if serveFrom != "" {
		if serveAddress == "" || serveFrom == target || serveFrom == source {
			return errors.New("a serving station needs its own identity and its RF address")
		}
		if last := lastRelay(relay, chain); last != "" && (last != serveAddress || relayKey != nil) {
			return errors.New("the serving station must be the relay next to the target, on the same service profile")
		}
		if serveKey, err = loadKey(serveKeyFile); err != nil {
			return err
		}
	}
	image, err := os.ReadFile(imagePath)
	if err != nil {
		return err
	}
	// Service.Start has already validated the selected chip and image.
	if len(image) < 256 || len(image) > MaxImage {
		return errors.New("invalid firmware size")
	}
	var signed, patch []byte
	var patchBase *Manifest
	if patchPath != "" {
		if manifestPath == "" || depotSlot < 0 || serveFrom != "" || preflightOnly {
			return errors.New("a patch needs its signed manifest and a storage slot, and is sent by this controller")
		}
		if patch, err = os.ReadFile(patchPath); err != nil {
			return err
		}
		if len(patch) == 0 || len(patch) >= len(image) {
			return errors.New("invalid patch size")
		}
	}
	if manifestPath != "" {
		if signed, err = os.ReadFile(manifestPath); err != nil {
			return err
		}
		m, err := ParseManifest(signed)
		if err != nil {
			return fmt.Errorf("signed manifest: %w", err)
		}
		if m.Delta != (patch != nil) {
			return errors.New("a delta manifest goes with its patch, and a patch with its delta manifest")
		}
		if m.Delta {
			patchBase = &m
		}
		if m.Board != uint32(board) || m.Size != uint32(len(image)) || m.SHA256 != sha256.Sum256(image) {
			return errors.New("the signed manifest does not describe the selected image and board")
		}
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	encoder := json.NewEncoder(io.MultiWriter(out, log))
	emit := func(name string, fields map[string]any) {
		event := map[string]any{"time": float64(clock.Now().UnixMilli()) / 1000, "event": name}
		for k, v := range fields {
			event[k] = v
		}
		_ = encoder.Encode(event)
	}
	var prep preparationConfig
	if len(preparation) > 0 {
		prep = preparation[0]
	}
	prep.Recipient = recipient
	prep.RelayRecipient = relayRecipient
	if prepareRouting && (prep.Signer == nil || recipient == "" || relay != "" && relayRecipient == "") {
		return errors.New("route preparation requires stored control credentials and RF recipients")
	}
	if preflightOnly && !prepareRouting {
		return errors.New("preflight requires route preparation")
	}
	br, err := openBridge(port, open, clock, emit)
	if err != nil {
		emit("engine_failed", map[string]any{"error": err.Error()})
		return err
	}
	e := &nativeEngine{preparation: prep, prepareRouting: prepareRouting, preflightOnly: preflightOnly, bridge: br, clock: clock, key: key, routeKey: routeKey, source: source, target: target, relay: relay, normal: profiles.Normal, transfer: profiles.Transfer, counterFile: counter, pauseFile: pause, event: emit, boardID: uint32(board)}
	e.savedNormal = profiles.Normal
	e.targetNormal = profiles.TargetNormal
	e.relayKey = relayKey
	e.chain = chain
	e.serveFrom, e.serveAddress, e.serveKey = serveFrom, serveAddress, serveKey
	if depotSlot < -1 || depotSlot > 1 {
		return errors.New("depot slot must be 1 or 2")
	}
	e.depotSlot, e.discardDepot = depotSlot, depotSlot >= 0 && opts.ReplaceExisting
	e.signedManifest, e.patch, e.patchBase = signed, patch, patchBase
	defer func() {
		closeErr := e.close()
		retErr = errors.Join(retErr, closeErr)
		if retErr != nil && (!errors.Is(retErr, errOperatorPause) || closeErr != nil) {
			e.emit("engine_failed", map[string]any{"error": retErr.Error()})
		}
	}()
	if relay != "" {
		route := []string{relay}
		for _, r := range chain {
			route = append(route, r.Call)
		}
		e.emit("route_selected", map[string]any{"via": relay, "relays": route, "chunk": 175})
	}
	err = e.update(image, opts)
	if errors.Is(err, errOperatorPause) {
		e.emit("operator_paused", nil)
	}
	return err
}

// MaxChain bounds the relays after the first one. Every relay adds a full
// repetition of each page and each answer to a transfer limited to two hours.
const MaxChain = 3

// parseChain reads "CALL[:RFNAME],CALL[:RFNAME]" for the relays after the
// first one, nearest first. Every station appears once on the route.
func parseChain(text, source, target, first string) ([]hop, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	seen := map[string]bool{source: true, target: true, first: true}
	var chain []hop
	for _, item := range strings.Split(text, ",") {
		call, rf, found := strings.Cut(strings.TrimSpace(item), ":")
		if !found {
			rf = call
		}
		if !address.MatchString(call) || !rfRecipient.MatchString(rf) {
			return nil, fmt.Errorf("invalid relay %q: use CALL-SSID or CALL-SSID:RFNAME", item)
		}
		if seen[call] {
			return nil, fmt.Errorf("relay %s appears twice on the route", call)
		}
		seen[call] = true
		chain = append(chain, hop{call, rf})
	}
	if len(chain) > MaxChain {
		return nil, fmt.Errorf("at most %d relays after the first one", MaxChain)
	}
	return chain, nil
}

// lastRelay is the relay that hears the target, "" without any relay.
func lastRelay(first string, chain []hop) string {
	if len(chain) > 0 {
		return chain[len(chain)-1].Call
	}
	return first
}

// serveInterrupted: the serving station could not transmit and gave up. The
// target keeps every page it stored, so the transfer can continue.
type serveInterrupted struct{ error }

// serveStopped describes a serving station that reports a failure.
func serveStopped(s *serveState) error {
	err := fmt.Errorf("serving station stopped with failure %d at %d bytes", s.Failure, s.Position)
	if s.Failure == serveSendFailed {
		return serveInterrupted{err}
	}
	return err
}

const (
	serveSendFailed = 2 // ServeEngine::SEND
	serveResumes    = 3
	// A power amplifier that is too hot needs minutes to cool.
	serveResumeWait = 3 * time.Minute
)

// serveImage has the serving station send its image, and starts it again from
// the last stored page when it had to stop because it could not transmit.
func (e *nativeEngine) serveImage(image []byte, sha [32]byte) (radioReply, error) {
	for resume := 1; ; resume++ {
		r, err := e.serveOnce(image, sha)
		var interrupted serveInterrupted
		if !errors.As(err, &interrupted) || resume > serveResumes {
			return r, err
		}
		e.emit("serve_interrupted", map[string]any{"server": e.serveFrom, "error": err.Error(), "resume": resume, "wait_seconds": serveResumeWait.Seconds()})
		if err = e.bridgeProfile(false); err == nil {
			if err = e.wait(serveResumeWait); err == nil {
				err = e.openSession()
			}
		}
		if err != nil {
			return radioReply{}, err
		}
	}
}

// prepareServing brings the serving station and the target to the transfer
// profile. It returns the serving station's answer to the report probe. A
// timeout means that one of them may be on either profile.
func (e *nativeEngine) prepareServing(server *nativeEngine) (radioReply, error) {
	relayed, chained := e.relay != "", len(e.chain) > 0
	server.fast, server.responseTimeout = false, e.normalTimeout
	idle := e.clock.Now()
	if _, err := server.hello(helloAttempts); err != nil {
		// %v: silence here is not a lost profile change, do not start again.
		if chained && errors.Is(err, errRadioTimeout) {
			return radioReply{}, fmt.Errorf("serving station %s does not answer through the other relays: each of them needs firmware OTA2.14 or later", e.serveFrom)
		}
		return radioReply{}, fmt.Errorf("serving station %s: %v", e.serveFrom, err)
	}
	if relayed {
		// The serving station is also the relay: it follows the profile change
		// it passes on to the target. Check first that its firmware can do both.
		r, err := server.request(opStatus, serveRelayV1, nil, e.normalTimeout, 3)
		if err != nil {
			return radioReply{}, fmt.Errorf("serving station %s: %w", e.serveFrom, err)
		}
		if r.Written != serveRelayV1 {
			return radioReply{}, fmt.Errorf("serving station %s cannot serve a target it relays to: update its firmware, or clear Served by", e.serveFrom)
		}
	} else if _, err := server.request(opPrepare, 0, e.fastPayload(), e.normalTimeout, 2); err != nil {
		return radioReply{}, fmt.Errorf("serving station transfer profile: %w", err)
	}
	if e.clock.Now().Sub(idle)+e.normalTimeout > 50*time.Second {
		// The target closes its session after 60 s without an order, and the
		// exchange with the serving station took much of that time.
		if err := e.openSession(); err != nil {
			return radioReply{}, err
		}
	}
	if err := e.enterFastOnce(); err != nil {
		return radioReply{}, err
	}
	server.fast, server.responseTimeout = true, e.responseTimeout
	if relayed {
		// Its session may have expired while the target changed profile.
		_, err := server.request(opStatus, 0, nil, 0, 4)
		if errors.Is(err, errRadioTimeout) {
			_, err = server.hello(helloAttempts)
		}
		if err != nil {
			return radioReply{}, fmt.Errorf("serving station not on the transfer profile: %w", err)
		}
	}
	capability, err := server.request(opStatus, serveReportsV1, nil, 0, 8)
	if err != nil {
		return radioReply{}, fmt.Errorf("serving station not on the transfer profile: %w", err)
	}
	return capability, nil
}

// serveOnce has the serving station send the image it runs. The target gets
// the signed manifest and the serving authorisation on the normal profile;
// both stations then use the transfer profile, the serving station runs the
// page loop, and this engine only polls its progress. The target checks the
// SHA-256 at WINDOW_FINISH; activation stays with this engine.
func (e *nativeEngine) serveOnce(image []byte, sha [32]byte) (radioReply, error) {
	chained := len(e.chain) > 0
	server := &nativeEngine{bridge: e.bridge, clock: e.clock, key: e.serveKey, source: e.source, target: e.serveFrom,
		normal: e.normal, transfer: e.transfer, normalTimeout: e.normalTimeout, responseTimeout: e.normalTimeout,
		windowTimeout: e.windowTimeout, counterFile: filepath.Join(filepath.Dir(e.counterFile), key(e.source+"\x00"+e.serveFrom)+".counter"),
		pauseFile: e.pauseFile, event: e.event}
	if chained {
		// The serving station is itself behind relays: its orders take them too.
		server.relay, server.routeKey, server.chain = e.relay, e.routeKey, e.chain
		if e.bridge.command("BRIDGE WATCH ROUTE?", "BRIDGE WATCH ROUTE AVAILABLE", time.Second, time.Second) != nil {
			return radioReply{}, fmt.Errorf("serving station %s is behind other relays: the USB controller needs firmware OTA2.14 or later to follow it", e.serveFrom)
		}
	}
	total := uint32(len(image))
	manifest := make([]byte, 40)
	binary.BigEndian.PutUint32(manifest[:4], total)
	copy(manifest[4:36], sha[:])
	binary.BigEndian.PutUint32(manifest[36:], e.boardID)
	// Both stations switch before the manifest: a target with an open
	// manifest refuses a profile change, as in the controller's own transfer.
	var capability radioReply
	var err error
	for round := 1; ; round++ {
		if capability, err = e.prepareServing(server); err == nil {
			break
		}
		if !errors.Is(err, errRadioTimeout) || round == linkRounds {
			return radioReply{}, err
		}
		e.emit("serve_preparation_retry", map[string]any{"server": e.serveFrom, "error": err.Error(), "round": round})
		if err = e.reopenSession(); err != nil {
			return radioReply{}, err
		}
	}
	plainManifest := manifest
	container := server.servedContainer(hex.EncodeToString(sha[:]), boardName(e.boardID))
	if container != 0 {
		// The serving station keeps this image compressed: the target reads the
		// same pages Graywolf would send it.
		total, manifest = container, compressedManifest(plainManifest, container)
	}
	if err = e.sendSignedManifest(); err != nil {
		return radioReply{}, err
	}
	initial, err := e.request(opWindowStart, 0, manifest, 12*time.Second, 16)
	if container != 0 && refusesCompression(err) {
		// The serving station then decodes the pages before sending them.
		var refused *protocolError
		errors.As(err, &refused)
		e.emit("compression_refused", map[string]any{"status": refused.Status})
		container, total, manifest = 0, uint32(len(image)), plainManifest
		initial, err = e.startUncompressed(manifest, refused.Status)
	}
	if err != nil {
		return radioReply{}, err
	}
	e.windowManifest = manifest
	if e.transferred = total; container != 0 {
		e.emit("compressed", map[string]any{"image_bytes": len(image), "container_bytes": total})
	}
	start := initial.Written
	if start > total || (start != total && start%4096 != 0) {
		return radioReply{}, errors.New("invalid durable receiver offset")
	}
	if start == total {
		return e.finishStored(total)
	}
	if _, err = e.request(opServeSource, 0, identity(e.serveAddress), 0, 8); err != nil {
		return radioReply{}, fmt.Errorf("target refused the serving station: %w", err)
	}
	body := append(append([]byte{}, identity(e.target)...), e.nonce[:]...)
	body = binary.BigEndian.AppendUint32(body, total)
	body = append(body, sha[:]...)
	body = binary.BigEndian.AppendUint32(body, e.boardID)
	body = binary.BigEndian.AppendUint32(body, start)
	// The two stations hear each other: no relay on that link.
	body = binary.BigEndian.AppendUint32(body, uint32(serveReplyTimeout/time.Millisecond))
	watch := capability.Written == serveReportsV1 && e.canWatch()
	switch {
	case chained && !watch:
		return radioReply{}, fmt.Errorf("serving station %s cannot send its reports through the other relays: update its firmware", e.serveFrom)
	case chained:
		body = append(body, byte(e.orderWindow()/time.Second))
	case watch:
		body = append(body, 1)
	}
	retries := server.retries
	if _, err = server.request(opServe, 0, body, 0, 4); err != nil {
		var refused *protocolError
		// A lost answer leaves the station serving. It then refuses the
		// repeated order as busy, or does not hear it while it transmits.
		if server.retries > retries && (errors.Is(err, errRadioTimeout) || errors.As(err, &refused) && refused.Status == statusBusy) {
			e.emit("serve_ack_missing", map[string]any{"server": e.serveFrom})
			err = nil
		}
	}
	if err != nil {
		var refused *protocolError
		if errors.As(err, &refused) && refused.Status == 4 {
			return radioReply{}, fmt.Errorf("serving station %s does not run this image", e.serveFrom)
		}
		return radioReply{}, err
	}
	e.emit("serve_started", map[string]any{"server": e.serveFrom, "written": start, "total": total})
	started := e.clock.Now()
	if chained {
		err = e.followChain(server, start, total)
	} else {
		err = e.followServing(server, start, total, watch)
	}
	if err != nil {
		// Pause and restart use the transfer profile. A signed terminal
		// failure on the normal profile means the server has already stopped.
		if e.fast && !errors.As(err, new(serveInterrupted)) {
			e.stopServing(server)
		}
		return radioReply{}, err
	}
	// Both stations return to the normal profile on their own.
	if err = e.bridgeProfile(false); err != nil {
		return radioReply{}, err
	}
	e.clock.Sleep(2 * time.Second)
	result, err := e.request(opWindowFinish, total, nil, max(12*time.Second, e.normalTimeout), 2)
	if errors.Is(err, errRadioTimeout) {
		// The last reports were lost or late, and the target closed its session.
		// It keeps the complete image: open a new session on it.
		if err = e.openSession(); err == nil {
			result, err = e.reopenImage()
		}
	}
	if err != nil {
		return radioReply{}, err
	}
	if result.Written != total {
		return radioReply{}, errors.New("incomplete finished image")
	}
	e.emit("verified", map[string]any{"elapsed_s": e.clock.Now().Sub(started).Seconds(), "start_offset": start, "served_by": e.serveFrom, "reply": result.Proof})
	return result, nil
}

// finishStored ends a transfer whose image the target already holds complete,
// after an activation that was not confirmed: the serving station has nothing
// to send. Both stations are still on the transfer profile.
func (e *nativeEngine) finishStored(total uint32) (radioReply, error) {
	e.emit("image_already_stored", map[string]any{"bytes": total})
	started := e.clock.Now()
	result, err := e.request(opWindowFinish, total, nil, 12*time.Second, 16)
	if err != nil {
		return radioReply{}, err
	}
	reopened, err := e.returnNormal()
	if err == nil && reopened {
		result, err = e.reopenImage()
	}
	if err != nil {
		return radioReply{}, err
	}
	if result.Written != total {
		return radioReply{}, errors.New("incomplete finished image")
	}
	e.emit("verified", map[string]any{"elapsed_s": e.clock.Now().Sub(started).Seconds(), "start_offset": total, "reply": result.Proof})
	return result, nil
}

// servedContainer is the size of the compressed copy of this image in the
// station's depot, or 0. Any failure only means that the image goes plain.
func (e *nativeEngine) servedContainer(sha, board string) uint32 {
	r, err := e.request(opDepotStatus, depotContainers, nil, 0, 4)
	if errors.Is(err, errRadioTimeout) {
		// Lost, or not passed on by a relay older than OTA2.14.
		e.emit("serve_depot_unanswered", map[string]any{"server": e.target})
	}
	if err != nil || r.Depot == nil {
		return 0
	}
	for _, slot := range r.Depot.Slots {
		if slot.Complete && slot.Compressed != 0 && slot.Compressed < slot.Size && slot.SHA256 == sha && slot.Board == board {
			return slot.Compressed
		}
	}
	return 0
}

// Listen on the service profile when both peers support reports. Otherwise
// follow the target's signed page ACKs. Keep one deadline, sequence and
// durable offset across all profile changes.
func (e *nativeEngine) followServing(server *nativeEngine, written, total uint32, reports bool) error {
	started := e.clock.Now()
	lastHeard, lastKeep := started, started
	var seq, repairs uint32
	restart := filepath.Join(filepath.Dir(e.pauseFile), "restart-server.request")
	if reports {
		if err := e.startWatch(written, total); err != nil {
			return err
		}
	}
	retryWatch := false
	for {
		if e.clock.Now().Sub(started) > 2*time.Hour {
			return errors.New("serving exceeded two hours")
		}
		if e.watching {
			_, restartErr := os.Stat(restart)
			orderPending := e.checkPause() != nil || restartErr == nil
			if orderPending || e.clock.Now().Sub(lastHeard) > 150*time.Second {
				// Orders use the existing listening windows on the transfer profile.
				// After radio silence only, resume WATCH on the next authenticated page.
				retryWatch = !orderPending
				e.emit("serve_follow_fast", map[string]any{"written": written, "recovery": retryWatch})
				if err := e.bridgeProfile(true); err != nil {
					return err
				}
				lastHeard, lastKeep = e.clock.Now(), e.clock.Now()
				continue
			}
			line, err := e.bridge.line()
			if err != nil {
				return err
			}
			r, ok := server.report(line, seq, written, total, repairs)
			if !ok {
				continue
			}
			s := r.Serve
			seq, written, repairs = r.Offset, s.Position, s.Repairs
			lastHeard = e.clock.Now()
			e.emit("serve_progress", map[string]any{"written": written, "total": total, "repairs": repairs, "report": seq, "failure": s.Failure, "state": s.State})
			switch s.State {
			case serveFailed:
				return serveStopped(s)
			case serveDone:
				return e.waitForFinalReports()
			}
			continue
		}
		// The bridge leaves the transfer profile after 300 s without a
		// transmission; this engine only listens, so it renews the profile.
		if e.clock.Now().Sub(lastKeep) > 60*time.Second {
			if err := e.bridgeProfile(true); err != nil {
				return err
			}
			lastKeep = e.clock.Now()
		}
		if err := e.checkPause(); err != nil {
			return err
		}
		if _, err := os.Stat(restart); err == nil {
			_ = os.Remove(restart)
			e.emit("serve_restart_requested", map[string]any{"server": e.serveFrom})
			if e.orderServer(server, opRestart) {
				e.emit("serve_restart_sent", map[string]any{"server": e.serveFrom})
				// It restarts without its session: the transfer cannot continue.
				return errors.New("serving station restarted on request; resume to continue")
			} else {
				e.emit("serve_restart_unconfirmed", map[string]any{"server": e.serveFrom})
			}
			lastHeard = e.clock.Now()
		}
		if e.clock.Now().Sub(lastHeard) > 90*time.Second {
			status, err := server.request(opServeStatus, 0, nil, 0, 3)
			if errors.Is(err, errRadioTimeout) {
				// A serving station that gave up is back on the normal profile.
				if err = e.bridgeProfile(false); err != nil {
					return err
				}
				server.fast, server.responseTimeout = false, e.normalTimeout
				status, err = server.request(opServeStatus, 0, nil, 0, 1)
				if errors.Is(err, errRadioTimeout) {
					// A restarted station ignores the old session: a new one
					// proves it is up and no longer serving.
					if _, herr := server.hello(1); herr == nil {
						if last, serr := server.request(opServeStatus, 0, nil, 0, 2); serr == nil && last.Serve != nil && last.Serve.State == serveFailed {
							return serveStopped(last.Serve)
						}
						return errors.New("serving station is no longer serving (restarted?); resume to continue")
					}
				}
				if perr := e.bridgeProfile(true); perr != nil {
					return perr
				}
				server.fast, server.responseTimeout = true, e.responseTimeout
				lastKeep = e.clock.Now()
			}
			switch {
			case errors.Is(err, errRadioTimeout):
				if e.clock.Now().Sub(lastHeard) > 10*time.Minute {
					return errors.New("neither the target nor the serving station is heard")
				}
			case err != nil:
				return err
			case status.Serve == nil:
				return errors.New("serving station sent no progress")
			case status.Serve.State == serveFailed:
				return serveStopped(status.Serve)
			case status.Serve.State == serveDone:
				return nil
			case status.Serve.State == 0:
				// Idle: the serving station restarted and lost the transfer.
				return errors.New("serving station is no longer serving (restarted?); resume to continue")
			default:
				lastHeard = e.clock.Now()
			}
			continue
		}
		line, err := e.bridge.line()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(line, "RX ") {
			continue
		}
		raw, err := hex.DecodeString(strings.TrimPrefix(line, "RX "))
		if err != nil {
			continue
		}
		var r radioReply
		if e.relay != "" {
			// The target is out of range: follow what the serving station sends.
			op, offset, ok := e.servedFrame(raw)
			if !ok {
				continue
			}
			lastHeard = e.clock.Now()
			if op == opReturn && written == total {
				return nil // the target has accepted the image; it confirms below
			}
			if op != opWindowQuery && op != opWindowFinish || offset <= written || offset > total {
				continue
			}
			// It asks for a page only once the target has stored the previous ones.
			r = radioReply{Op: opWindowQuery, Written: offset}
		} else {
			if r, err = decodeReply(e.key, e.serveAddress, e.target, raw); err != nil || r.Nonce != e.nonce {
				continue
			}
			lastHeard = e.clock.Now()
		}
		if r.Op == opWindowFinish && r.Status == 0 && r.Written == total {
			e.emit("serve_progress", map[string]any{"written": total, "total": total})
			if reports {
				return e.wait(2*e.normal.airtime(71) + 4*time.Second)
			}
			return nil // the target has checked the SHA-256
		}
		if r.Op == opWindowFinish && r.Status != 0 {
			return fmt.Errorf("target refused the served image (status %d)", r.Status)
		}
		if r.Op == opWindowQuery && r.Status == 0 && r.Written > written && r.Written <= total && (r.Written == total || r.Written%4096 == 0) {
			written = r.Written
			e.emit("serve_progress", map[string]any{"written": written, "total": total})
			if retryWatch && written < total {
				retryWatch = false
				if err := e.startWatch(written, total); err != nil {
					return err
				}
				lastHeard = e.clock.Now()
			}
		}
	}
}

// followChain follows a station that serves behind other relays. Those relays
// return to their own service after 60 s; only the reports of the serving
// station come through them, on the normal profile. It also takes orders there,
// for a moment after one report in four.
func (e *nativeEngine) followChain(server *nativeEngine, written, total uint32) error {
	started := e.clock.Now()
	heard, asked := started, started
	var ordered time.Time
	var seq, repairs uint32
	restart := filepath.Join(filepath.Dir(e.pauseFile), "restart-server.request")
	server.closing = true // a pause request must not block the orders below
	if err := e.startWatch(written, total); err != nil {
		return err
	}
	for {
		now := e.clock.Now()
		switch {
		case !e.watching:
			return errors.New("the USB controller stopped following the serving station; resume to continue")
		case now.Sub(started) > 2*time.Hour:
			return errors.New("serving exceeded two hours")
		case now.Sub(heard) > 10*time.Minute:
			return errors.New("serving station not heard for ten minutes; resume to continue")
		case now.Sub(asked) > 150*time.Second && now.Sub(heard) > 150*time.Second:
			// It answers here only when it no longer serves.
			asked = now
			if err := e.bridgeProfile(false); err != nil {
				return err
			}
			status, err := server.request(opServeStatus, 0, nil, e.normalTimeout, 1)
			if errors.Is(err, errRadioTimeout) {
				if _, herr := server.hello(1); herr == nil {
					if last, serr := server.request(opServeStatus, 0, nil, 0, 2); serr == nil && last.Serve != nil && last.Serve.State == serveFailed {
						return serveStopped(last.Serve)
					}
					return errors.New("serving station is no longer serving (restarted?); resume to continue")
				}
			} else if err != nil {
				return err
			} else if status.Serve == nil {
				return errors.New("serving station sent no progress")
			} else {
				switch status.Serve.State {
				case serveFailed:
					return serveStopped(status.Serve)
				case serveDone:
					return nil
				case 0:
					return errors.New("serving station is no longer serving (restarted?); resume to continue")
				}
				heard = e.clock.Now()
			}
			if err = e.startWatch(written, total); err != nil {
				return err
			}
			continue
		}
		line, err := e.bridge.line()
		if err != nil {
			return err
		}
		r, ok := server.report(line, seq, written, total, repairs)
		if !ok {
			continue
		}
		s := r.Serve
		seq, written, repairs, heard = r.Offset, s.Position, s.Repairs, e.clock.Now()
		e.emit("serve_progress", map[string]any{"written": written, "total": total, "repairs": repairs, "report": seq, "failure": s.Failure, "state": s.State})
		switch s.State {
		case serveFailed:
			return serveStopped(s)
		case serveDone:
			return e.waitForFinalReports()
		}
		pause := e.checkPause()
		_, restartErr := os.Stat(restart)
		if pause == nil && restartErr != nil || seq%serveOrderEvery != 0 {
			continue
		}
		op := byte(opServeStop)
		if pause == nil {
			op = opRestart
			e.emit("serve_restart_requested", map[string]any{"server": e.serveFrom})
		}
		if ordered.IsZero() {
			ordered = heard
		}
		if err = e.bridgeProfile(false); err != nil {
			return err
		}
		if _, err = server.request(op, 0, nil, e.normalTimeout, 1); err == nil {
			_ = os.Remove(restart)
			if op == opServeStop {
				e.emit("serve_stopped", map[string]any{"server": e.serveFrom})
				return pause
			}
			e.emit("serve_restart_sent", map[string]any{"server": e.serveFrom})
			return errors.New("serving station restarted on request; resume to continue")
		}
		if op == opServeStop {
			e.emit("serve_stop_unconfirmed", map[string]any{"server": e.serveFrom})
			if e.clock.Now().Sub(ordered) > 15*time.Minute {
				return pause // it ends the transfer by itself
			}
		} else {
			e.emit("serve_restart_unconfirmed", map[string]any{"server": e.serveFrom})
		}
		if err = e.startWatch(written, total); err != nil {
			return err
		}
	}
}

// servedFrame reads a frame of the serving station to the target in this
// session. It carries no tag: it shows progress and never permits activation.
func (e *nativeEngine) servedFrame(raw []byte) (op byte, offset uint32, ok bool) {
	if len(raw) < 51 || !bytes.Equal(raw[:4], []byte{0x3c, 0xff, 0x7e, 2}) || !bytes.Equal(raw[5:13], e.nonce[:]) ||
		!bytes.Equal(raw[19:27], identity(e.serveAddress)) || !bytes.Equal(raw[27:35], identity(e.target)) {
		return 0, 0, false
	}
	return raw[4], binary.BigEndian.Uint32(raw[13:17]), true
}

// orderServer sends a signed order to the serving station. It sends almost
// without a break and listens briefly after every third page the target
// commits: the order is sent as soon as the target's answer is heard, then
// repeated on the following answers, for at most 60 seconds.
func (e *nativeEngine) orderServer(server *nativeEngine, op byte) bool {
	server.closing = true // a pause request must not block the order
	defer func() { server.closing = false }()
	deadline := e.clock.Now().Add(60 * time.Second)
	for e.clock.Now().Before(deadline) {
		line, err := e.bridge.line()
		if err != nil {
			return false
		}
		if !strings.HasPrefix(line, "RX ") {
			continue
		}
		raw, err := hex.DecodeString(strings.TrimPrefix(line, "RX "))
		if err != nil {
			continue
		}
		if e.relay != "" {
			// The target's answer is not heard here: leave it time to pass.
			if sent, _, ok := e.servedFrame(raw); !ok || sent != opWindowQuery {
				continue
			}
			e.clock.Sleep(e.transfer.airtime(61) + 200*time.Millisecond)
		} else if r, err := decodeReply(e.key, e.serveAddress, e.target, raw); err != nil || r.Nonce != e.nonce {
			continue
		}
		if _, err = server.request(op, 0, nil, 0, 1); err == nil {
			return true
		}
	}
	// Target silent: the serving station may already be waiting for it.
	_, err := server.request(op, 0, nil, 0, 3)
	return err == nil
}

// stopServing stops the serving station, which then returns the target to its
// normal profile. This controller leaves the transfer profile either way.
func (e *nativeEngine) stopServing(server *nativeEngine) {
	if e.orderServer(server, opServeStop) {
		e.emit("serve_stopped", map[string]any{"server": e.serveFrom})
	} else {
		e.emit("serve_stop_unconfirmed", map[string]any{"server": e.serveFrom})
	}
	if e.fast {
		_ = e.bridgeProfile(false)
	}
}
