package radioota

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// servePort adds a serving station B to the simulated target. B answers its
// own authenticated session and, on SERVE, writes its running image into the
// target as the firmware's page loop would.
type servePort struct {
	canRelay                       bool // firmware able to serve the target it relays to
	finishing                      bool
	capable, watchBridge, watching bool
	hasDepot, depotSilent          bool
	container                      []byte // compressed copy in the depot
	depotSHA                       []byte
	reportMode                     string
	reportSeq                      uint32
	*fakeOTA
	key                  []byte
	name, address        string
	nonce                [8]byte
	counter              uint32
	running              []byte
	authorised           string
	serveBody            []byte
	polls, servingPolls  int
	fail                 string
	targetOps, serverOps []byte
	// While serving, the target's answers to the serving station reach the bridge.
	serving   bool
	servedPos uint32
	started   time.Time
	fast      bool // bridge profile, as set by PROFILE 0/1
	pauseAt   uint32
	restartAt uint32
	restarted bool
	stopped   bool
	listening bool // the serving station is in its listening window
	pages     int
	direct    int // frames sent to an out-of-range target
	// chained: the serving station is behind another relay, which brings its
	// frames on the normal profile and takes orders back.
	chained, watchRoute bool
	reportAt            time.Time
}

func (s *servePort) Read(b []byte) (int, error) {
	if s.serving && s.pauseAt != 0 && s.servedPos >= s.pauseAt {
		os.WriteFile(s.pauseFile, []byte("pause"), 0600)
		s.pauseAt = 0
	}
	if s.serving && s.restartAt != 0 && s.servedPos >= s.restartAt {
		os.WriteFile(filepath.Join(filepath.Dir(s.pauseFile), "restart-server.request"), []byte("restart"), 0600)
		s.restartAt = 0
	}
	if s.serving && s.rx.Len() == 0 && s.watching {
		if (s.reportMode == "lost" && s.pages == 0) || (s.reportMode == "gap" && s.reportSeq == 1 && s.pages == 0) {
			if s.reportMode == "gap" && s.chained && s.clock.at.Sub(s.reportAt) > 400*time.Second {
				s.pages = 1 // heard again
			}
			return s.fakeOTA.Read(b)
		}
		s.clock.Sleep(62 * time.Second)
		s.reportSeq++
		s.servedPos += 4096
		state, failure := byte(1), byte(0)
		if s.reportMode == "failure" {
			state, failure, s.serving = serveFailed, 3, false
		} else if s.servedPos >= uint32(len(s.running)) {
			s.servedPos = uint32(len(s.running))
			s.serving = false
			state = serveDone
			copy(s.fakeOTA.received, s.running)
			if s.reportMode == "corrupt" {
				s.fakeOTA.received[1] ^= 1
			}
			s.fakeOTA.committed = s.servedPos
			s.reportSeq++ // the first terminal report was lost
		}
		s.listening, s.reportAt = s.reportSeq%4 == 0, s.clock.at
		if s.reportSeq != 2 {
			s.reply(opServeStatus, 0, s.reportSeq, reportBody(state, failure, s.servedPos, uint32(len(s.running)), 3))
		}
		return s.fakeOTA.Read(b)
	}
	if s.chained && !s.watching {
		return s.fakeOTA.Read(b) // nothing of the served pages is heard here
	}
	if s.serving && s.rx.Len() == 0 && s.relay != "" {
		s.relayedPage()
		return s.fakeOTA.Read(b)
	}
	if s.serving && s.rx.Len() == 0 {
		total := uint32(len(s.running))
		op, payload := byte(opWindowQuery), []byte{}
		if s.servedPos < total {
			s.servedPos = min(total, s.servedPos+4096)
			s.pages++
			s.listening = s.pages%3 == 0
		} else {
			op, s.serving = opWindowFinish, false
			copy(s.fakeOTA.received, s.running)
			s.fakeOTA.committed = total
		}
		payload = append(payload, op, 0)
		payload = binary.BigEndian.AppendUint32(payload, s.servedPos)
		if op == opWindowQuery {
			payload = binary.BigEndian.AppendUint32(payload, 0xffffffff)
		}
		raw := []byte{0x3c, 0xff, 0x7e, 2, 128}
		raw = append(raw, s.fakeOTA.nonce[:]...)
		raw = binary.BigEndian.AppendUint32(raw, 0)
		raw = binary.BigEndian.AppendUint16(raw, uint16(len(payload)))
		raw = append(raw, identity(s.target)...)
		raw = append(raw, identity(s.address)...)
		raw = append(raw, payload...)
		raw = append(raw, independentTag(s.fakeOTA.key, "LORA-APRS-OTA2", raw)...)
		fmt.Fprintf(&s.rx, "RX %x\n", raw)
		s.clock.Sleep(3 * time.Second)
	}
	return s.fakeOTA.Read(b)
}

// relayedPage: the target is out of range. The bridge hears only the untagged
// frames the serving station sends to it, never its answers.
func (s *servePort) relayedPage() {
	total := uint32(len(s.running))
	op, offset := byte(opWindowQuery), s.servedPos
	switch {
	case s.servedPos < total:
		s.servedPos = min(total, s.servedPos+4096)
		s.pages++
		s.listening = s.pages%3 == 0
	case !s.finishing:
		op, s.finishing = opWindowFinish, true
	default:
		op, offset, s.serving = opReturn, 0, false
		copy(s.fakeOTA.received, s.running)
		s.fakeOTA.committed = total
	}
	raw := append([]byte{0x3c, 0xff, 0x7e, 2, op}, s.fakeOTA.nonce[:]...)
	raw = binary.BigEndian.AppendUint32(raw, offset)
	raw = append(raw, 0, 0)
	raw = append(raw, identity(s.address)...)
	raw = append(raw, identity(s.target)...)
	raw = append(raw, make([]byte, 16)...)
	fmt.Fprintf(&s.rx, "RX %x\n", raw)
	s.clock.Sleep(3 * time.Second)
}

func (s *servePort) reply(op, status byte, offset uint32, body []byte) {
	payload := []byte{op, status, 0, 0, 0, 0}
	if op == opStatus && offset == serveReportsV1 && s.capable {
		binary.BigEndian.PutUint32(payload[2:], serveReportsV1)
	}
	if op == opStatus && offset == serveRelayV1 && s.canRelay {
		binary.BigEndian.PutUint32(payload[2:], serveRelayV1)
	}
	payload = append(payload, body...)
	raw := []byte{0x3c, 0xff, 0x7e, 2, 128}
	raw = append(raw, s.nonce[:]...)
	raw = binary.BigEndian.AppendUint32(raw, offset)
	raw = binary.BigEndian.AppendUint16(raw, uint16(len(payload)))
	raw = append(raw, identity(s.name)...)
	raw = append(raw, identity(s.source)...)
	raw = append(raw, payload...)
	raw = append(raw, independentTag(s.key, "LORA-APRS-OTA2", raw)...)
	if s.chained {
		raw = append(append([]byte{0x3c, 0xff, 0x7d, 1, 3}, identity(s.relay)...), raw...)
		raw = append(raw, independentTag(s.routeKey, "LORA-APRS-OTA-HOP1", raw)...)
	}
	fmt.Fprintf(&s.rx, "RX %x\n", raw)
}

func (s *servePort) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	if line == "BRIDGE WATCH?" {
		if s.watchBridge {
			s.rx.WriteString("BRIDGE WATCH AVAILABLE\n")
		}
		return len(b), nil
	}
	if line == "BRIDGE WATCH ROUTE?" {
		if s.watchRoute {
			s.rx.WriteString("BRIDGE WATCH ROUTE AVAILABLE\n")
		}
		return len(b), nil
	}
	if line == "BRIDGE WATCH" && s.watchBridge {
		s.watching, s.fast = true, false
		s.rx.WriteString("BRIDGE WATCH OK\n")
		return len(b), nil
	}
	if s.watching && strings.HasPrefix(line, "TX ") {
		return 0, errors.New("transmit during passive monitoring")
	}
	if strings.HasPrefix(line, "PROFILE ") {
		s.watching = false
		s.fast = line == "PROFILE 1"
	}
	if !strings.HasPrefix(line, "TX ") {
		return s.fakeOTA.Write(b)
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(line, "TX "))
	if err != nil || len(raw) < 51 {
		return 0, errors.New("bad frame")
	}
	if routed := bytes.Equal(raw[:4], routePrefix); routed || s.relay != "" && !bytes.Equal(raw[27:35], identity(s.name)) {
		if !routed {
			s.direct++ // the target does not hear this controller
			s.rx.WriteString("TXDONE 0\n")
			return len(b), nil
		}
		raw = raw[13 : len(raw)-16]
	}
	if !bytes.Equal(raw[27:35], identity(s.name)) {
		if raw[4] == opPrepare && s.fakeOTA.manifestCount > 0 {
			// Firmware: PREPARE_FAST needs pages.state == IDLE.
			s.rx.WriteString("TXDONE 0\n")
			s.fakeOTA.reply(opPrepare, 1, 0, nil)
			return len(b), nil
		}
		if raw[4] == opServeSource {
			s.targetOps = append(s.targetOps, raw[4])
			s.authorised = strings.TrimRight(string(raw[35:43]), "\x00")
			if s.fail == "unauthorised" {
				s.rx.WriteString("TXDONE 0\n")
				s.fakeOTA.reply(opServeSource, 2, 0, nil)
				return len(b), nil
			}
			s.rx.WriteString("TXDONE 0\n")
			s.fakeOTA.reply(opServeSource, 0, 0, nil)
			return len(b), nil
		}
		return s.fakeOTA.Write(b)
	}
	s.rx.WriteString("TXDONE 0\n")
	if !hmac.Equal(raw[len(raw)-16:], independentTag(s.key, "LORA-APRS-OTA2", raw[:len(raw)-16])) {
		return len(b), nil
	}
	op, offset, body := raw[4], binary.BigEndian.Uint32(raw[13:17]), raw[35:len(raw)-16]
	if s.fail == "deaf" {
		return len(b), nil // a relay on the way does not pass its orders on
	}
	if s.chained && s.serving {
		// It hears the normal profile only just after some of its reports.
		window := time.Duration(s.serveBody[64]) * time.Second
		if s.fast || !s.listening || s.clock.at.Sub(s.reportAt) > window {
			return len(b), nil
		}
	}
	s.serverOps = append(s.serverOps, op)
	if op == opHello {
		if offset <= s.counter {
			return len(b), nil
		}
		s.counter = offset
		s.nonce = [8]byte{7, 7, 7, 7, 7, 7, 7, byte(offset)}
		s.reply(op, 0, offset, nil)
		return len(b), nil
	}
	if !bytes.Equal(raw[5:13], s.nonce[:]) {
		return len(b), nil
	}
	switch op {
	case opPrepare, opStatus:
		s.reply(op, 0, offset, nil)
	case opDepotStatus:
		if s.depotSilent {
			return len(b), nil
		}
		if !s.hasDepot {
			s.reply(op, 1, offset, nil)
			return len(b), nil
		}
		// Slot 1 is empty; slot 2 holds the image, compressed or not.
		body := make([]byte, 1+2*depotSlotBytes)
		body[0] = 1
		slot := body[1+depotSlotBytes:]
		slot[0] = 1
		sum := sha256.Sum256(s.image)
		binary.BigEndian.PutUint32(slot[1:5], uint32(len(s.image)))
		binary.BigEndian.PutUint32(slot[5:9], s.board)
		copy(slot[9:41], sum[:])
		if s.depotSHA != nil {
			copy(slot[9:41], s.depotSHA)
		}
		if s.container != nil && offset == depotContainers {
			body = binary.BigEndian.AppendUint32(body, 0)
			body = binary.BigEndian.AppendUint32(body, uint32(len(s.container)))
		}
		s.reply(op, 0, offset, body)
	case opServe:
		s.serveBody = append([]byte{}, body...)
		size := binary.BigEndian.Uint32(body[16:20])
		if s.container != nil {
			s.running = s.image // decoded by the serving station
			if int(size) == len(s.container) {
				s.running = s.container
			}
		}
		validLength := len(body) == 64 || (s.capable && len(body) == 65 && (body[64] == 1) != s.chained && body[64] <= 45)
		if !validLength || s.authorised != s.address || !bytes.Equal(body[:8], identity(s.target)) ||
			!bytes.Equal(body[8:16], s.fakeOTA.nonce[:]) || int(size) != len(s.running) {
			s.reply(op, 1, offset, nil)
			return len(b), nil
		}
		if s.fail == "other-image" {
			s.reply(op, 4, offset, nil)
			return len(b), nil
		}
		s.reply(op, 0, offset, nil)
		s.started = s.clock.at
		if s.fail == "" {
			s.serving, s.servedPos = true, binary.BigEndian.Uint32(body[56:60])
		}
	case opRestart:
		if !s.listening {
			return len(b), nil
		}
		s.serving, s.restarted = false, true
		s.reply(op, 0, offset, nil)
	case opServeStop:
		if !s.listening {
			return len(b), nil // transmitting: the order is not heard
		}
		s.serving, s.stopped = false, true
		s.reply(op, 0, offset, nil)
	case opServeStatus:
		if s.fail == "session-lost" {
			return len(b), nil // restarted: the old session is ignored
		}
		if s.fail == "restarted" || s.restarted {
			body := []byte{0, 0}
			body = binary.BigEndian.AppendUint32(body, 0)
			body = binary.BigEndian.AppendUint32(body, 0)
			body = binary.BigEndian.AppendUint32(body, 0)
			s.reply(op, 0, offset, body)
			return len(b), nil
		}
		if s.fail == "gave-up" {
			if s.fast {
				return len(b), nil // the serving station is back on the normal profile
			}
			body := []byte{serveFailed, 3}
			body = binary.BigEndian.AppendUint32(body, 4096)
			body = binary.BigEndian.AppendUint32(body, uint32(len(s.running)))
			body = binary.BigEndian.AppendUint32(body, 0)
			s.reply(op, 0, offset, body)
			return len(b), nil
		}
		s.polls++
		state, failure, position := byte(1), byte(0), uint32(0)
		if s.polls >= 3 {
			if s.fail == "serve-fails" {
				state, failure = serveFailed, 3
			} else {
				// The page loop is complete: the target holds every page.
				copy(s.fakeOTA.received, s.running)
				s.fakeOTA.committed = uint32(len(s.running))
				state, position = serveDone, uint32(len(s.running))
			}
		}
		body := []byte{state, failure}
		body = binary.BigEndian.AppendUint32(body, position)
		body = binary.BigEndian.AppendUint32(body, uint32(len(s.running)))
		body = binary.BigEndian.AppendUint32(body, 3)
		s.reply(op, 0, offset, body)
	default:
		s.reply(op, 1, offset, nil)
	}
	return len(b), nil
}

func serveArgs(t *testing.T, s *servePort) []string {
	args := nativeArgs(t, s.fakeOTA)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "serve.key")
	if err := os.WriteFile(keyFile, []byte(base64.RawURLEncoding.EncodeToString(s.key)), 0600); err != nil {
		t.Fatal(err)
	}
	return append(args, "--serve-from", s.name, "--serve-address", s.address, "--serve-key-file", keyFile)
}

func newServePort(fail string) *servePort {
	p := newFakeOTA(0x54474732)
	p.image = bytes.Repeat([]byte{0x5a}, 9000)
	p.image[0] = 0xe9
	return &servePort{fakeOTA: p, key: bytes.Repeat([]byte{0x33}, 32), name: "F4MLV-10", address: "F4MLV-10", running: p.image, fail: fail}
}

func TestServedTransferAuthorisesActivatesAndSendsNoBlocks(t *testing.T) {
	s := newServePort("")
	var out bytes.Buffer
	if err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock); err != nil {
		t.Fatal(err, out.String())
	}
	if len(s.dataOffsets) != 0 {
		t.Fatalf("controller sent %d firmware blocks itself", len(s.dataOffsets))
	}
	if s.authorised != "F4MLV-10" || !bytes.Equal(s.received, s.image) || s.pending {
		t.Fatal("served image not authorised, received or confirmed")
	}
	if got := binary.BigEndian.Uint32(s.serveBody[56:60]); got != 0 {
		t.Fatal("durable start", got)
	}
	if s.polls != 0 {
		t.Fatal("progress came from the target's answers; the serving station is not polled", s.polls)
	}
	if n := strings.Count(out.String(), "serve_progress"); n < 3 {
		t.Fatal("progress events", n)
	}
	for _, event := range []string{"serve_started", "serve_progress", "verified", "radio_confirmed"} {
		if !strings.Contains(out.String(), event) {
			t.Fatal(event, out.String())
		}
	}
}

func TestServedTransferFailures(t *testing.T) {
	for fail, want := range map[string]string{
		"unauthorised": "refused the serving station",
		"other-image":  "does not run this image",
		"serve-fails":  "failure 3",
	} {
		t.Run(fail, func(t *testing.T) {
			s := newServePort(fail)
			var out bytes.Buffer
			err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
			if s.pending || s.fakeOTA.running != 0x10000 || len(s.dataOffsets) != 0 {
				t.Fatal("no activation and no controller blocks after a failed serve")
			}
		})
	}
	s := newServePort("")
	s.relay = "F4MLV-11"
	err := runNative(serveArgs(t, s), &bytes.Buffer{}, func(string) (otaPort, error) { return s, nil }, s.clock)
	if err == nil || !strings.Contains(err.Error(), "next to the target") {
		t.Fatal("a serving station that is not the last relay must be refused", err)
	}
}

func TestServedTransferPauseStopsTheServingStation(t *testing.T) {
	s := newServePort("")
	s.pauseAt = 4096
	var out bytes.Buffer
	err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
	if !errors.Is(err, errOperatorPause) {
		t.Fatal(err, out.String())
	}
	if !s.stopped || s.serving || s.pending || s.fakeOTA.running != 0x10000 {
		t.Fatal("pause must stop the serving station without activation")
	}
	for _, event := range []string{"serve_stopped", "controller_service_restored"} {
		if !strings.Contains(out.String(), event) {
			t.Fatal(event, out.String())
		}
	}
	if strings.Contains(out.String(), "restoration_unconfirmed") {
		t.Fatal("a stopped serve is a clean pause", out.String())
	}
}

func TestServedTransferKeepsTheBridgeOnTheTransferProfile(t *testing.T) {
	s := newServePort("")
	s.image = bytes.Repeat([]byte{0x5a}, 300000)
	s.image[0] = 0xe9
	s.running = s.image
	var out bytes.Buffer
	if err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock); err != nil {
		t.Fatal(err, out.String())
	}
	if n := strings.Count(out.String(), "PROFILE 1"); n < 4 {
		t.Fatal("transfer profile renewals during a 220-second serve", n)
	}
}

func TestServedFailureReachesTheJob(t *testing.T) {
	s := newServePort("other-image")
	root := t.TempDir()
	svc := New(root, func(args []string, out io.Writer) error {
		return runNative(args, out, func(string) (otaPort, error) { return s, nil }, s.clock)
	})
	line := `{"event":"engine_failed","error":"serving station F4MLV-10 does not run this image\nradio response timeout"}`
	j := &Job{State: "running", dir: root}
	svc.run(j, func(args []string, out io.Writer) error {
		fmt.Fprintln(out, line)
		return errors.New("failed")
	}, nil)
	if j.State != "failed" || j.Error != "serving station F4MLV-10 does not run this image." {
		t.Fatalf("%+v", j)
	}
}

func TestServedTransferFindsAServingStationThatGaveUp(t *testing.T) {
	s := newServePort("gave-up")
	var out bytes.Buffer
	err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
	if err == nil || !strings.Contains(err.Error(), "failure 3") {
		t.Fatal(err, out.String())
	}
	if elapsed := s.clock.at.Sub(s.started); elapsed > 4*time.Minute {
		t.Fatal("a serving station back on the normal profile must be found quickly", elapsed)
	}
}

func TestServedTransferNoticesARestartedServingStation(t *testing.T) {
	s := newServePort("restarted")
	var out bytes.Buffer
	err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
	if err == nil || !strings.Contains(err.Error(), "no longer serving") {
		t.Fatal(err)
	}
	if elapsed := s.clock.at.Sub(s.started); elapsed > 4*time.Minute {
		t.Fatal(elapsed)
	}
}

func TestServedTransferRestartsTheServingStationOnRequest(t *testing.T) {
	s := newServePort("")
	s.image = bytes.Repeat([]byte{0x5a}, 60000)
	s.image[0] = 0xe9
	s.running = s.image
	s.restartAt = 8192
	var out bytes.Buffer
	err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
	if err == nil || !strings.Contains(err.Error(), "restarted on request") || !s.restarted {
		t.Fatal(err, s.restarted)
	}
	for _, event := range []string{"serve_restart_requested", "serve_restart_sent"} {
		if !strings.Contains(out.String(), event) {
			t.Fatal(event)
		}
	}
	if s.pending || s.fakeOTA.running != 0x10000 {
		t.Fatal("no activation after a serving station restart")
	}
}

func TestServedTransferFindsARestartedStationThroughANewSession(t *testing.T) {
	s := newServePort("session-lost")
	var out bytes.Buffer
	err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
	if err == nil || !strings.Contains(err.Error(), "no longer serving") {
		t.Fatal(err)
	}
	// Found through a new session on the slow normal profile, well before the
	// 10-minute silence limit.
	if elapsed := s.clock.at.Sub(s.started); elapsed > 6*time.Minute {
		t.Fatal(elapsed)
	}
}
