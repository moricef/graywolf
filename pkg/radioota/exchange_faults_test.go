package radioota

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every order of an update is lost, answered twice, answered late, left
// unanswered, or followed by a restart of the station that received it. The
// update must succeed, or stop without harm and succeed when started again.

type stationState struct {
	armed, fast, pages bool
	next               bool
	switchAt, last     time.Time
}

// exchangeSim adds to the simulated stations what those faults depend on in
// the firmware (rf_ota.cpp): which profile each one listens on, the 60-second
// session and profile lease, and what a session forgets when it ends.
type exchangeSim struct {
	otaPort
	p           *fakeOTA
	s           *servePort // nil without a serving station
	oldSHA      [32]byte
	bridgeFast  bool
	target      stationState
	server      stationState
	deafUntil   time.Time
	pendingFrom time.Time
	wasServing  bool

	fault  string
	who    byte // 't' or 's'
	op     byte
	nth    int
	counts map[[2]byte]int
	late   []byte
	fired  bool
}

func (x *exchangeSim) closeTarget() {
	x.target = stationState{}
	x.p.sessionClosed = true
	x.p.manifestCount, x.p.applyPolls, x.p.mask, x.p.depot = 0, 0, 0, 0
}

func (x *exchangeSim) closeServer() {
	x.server = stationState{}
	x.s.nonce = [8]byte{}
	x.s.serving = false
}

func (x *exchangeSim) rollback() {
	x.p.running, x.p.boot, x.p.version, x.p.pending = 0x10000, 0x10000, "old", false
	x.p.sha = x.oldSHA
	x.closeTarget()
}

func (x *exchangeSim) step() {
	now := x.p.clock.at
	if x.s != nil {
		if x.s.serving {
			x.target.last, x.server.last = now, now
		} else if x.wasServing {
			x.target.fast, x.server.fast = false, false
			x.target.last, x.server.last = now, now
		}
		x.wasServing = x.s.serving
	}
	for _, st := range []*stationState{&x.target, &x.server} {
		if !st.switchAt.IsZero() && !now.Before(st.switchAt) {
			st.fast, st.switchAt = st.next, time.Time{}
		}
		if st.armed && now.Sub(st.last) > 60*time.Second {
			if st == &x.target {
				x.closeTarget()
			} else {
				x.closeServer()
			}
		}
	}
	if x.p.pending && !x.pendingFrom.IsZero() && now.Sub(x.pendingFrom) > 180*time.Second {
		x.rollback()
	}
}

func (x *exchangeSim) Read(b []byte) (int, error) {
	x.step()
	n, err := x.otaPort.Read(b)
	x.step()
	return n, err
}

func (x *exchangeSim) Write(b []byte) (int, error) {
	x.step()
	line := strings.TrimSpace(string(b))
	if strings.HasPrefix(line, "PROFILE ") {
		x.bridgeFast = line == "PROFILE 1"
	}
	if line == "BRIDGE WATCH" || line == "BRIDGE OFF" {
		x.bridgeFast = false
	}
	if !strings.HasPrefix(line, "TX ") {
		return x.otaPort.Write(b)
	}
	if len(x.late) > 0 {
		x.p.rx.Write(x.late)
		x.late = nil
	}
	raw, _ := hex.DecodeString(line[3:])
	if raw[2] == 0x7d {
		raw = raw[13 : len(raw)-16]
	}
	who, st := byte('t'), &x.target
	if x.s != nil && bytes.Equal(raw[27:35], identity(x.s.name)) {
		who, st = 's', &x.server
	}
	op, offset := raw[4], binary.BigEndian.Uint32(raw[13:17])
	id := [2]byte{who, op}
	x.counts[id]++
	hit := !x.fired && x.fault != "" && who == x.who && op == x.op && x.counts[id] == x.nth
	x.fired = x.fired || hit
	refuse := func(status byte) (int, error) {
		x.p.rx.WriteString("TXDONE 0\n")
		if who == 's' {
			x.s.reply(op, status, offset, nil)
		} else {
			x.p.reply(op, status, offset, nil)
		}
		return len(b), nil
	}
	if hit && x.fault == "request lost" || x.bridgeFast != st.fast || x.p.clock.at.Before(x.deafUntil) && who == 't' {
		x.p.rx.WriteString("TXDONE 0\n")
		return len(b), nil
	}
	current := x.p.lastCounter
	if who == 's' {
		current = x.s.counter
	}
	before := x.p.rx.Len()
	refused := byte(0)
	switch {
	case op == opHello && st.armed && offset != current:
		refused = statusBusy
	case op != opHello && !st.armed:
	case who == 's' && op == opServe && x.s.serving:
		refused = statusBusy
	case who == 't' && op == opPrepare && x.target.pages:
		refused = 1
	case who == 't' && op == opDepotSelect && x.target.pages:
		refused = statusBusy
	case who == 't' && !x.target.pages && (op == opWindowFinish || op == opWindowActivate || op == opServeSource || op == opDeltaApply):
		refused = 1
	}
	var n int
	var err error
	if refused != 0 {
		n, err = refuse(refused)
	} else {
		if op == opHello {
			st.armed = true
		}
		if st.armed {
			st.last = x.p.clock.at
			if x.s != nil && x.s.relay != "" {
				x.server.last = st.last // it relays the frame
			}
		}
		wasPending := x.p.pending
		n, err = x.otaPort.Write(b)
		switch {
		case !st.armed:
		case op == opPrepare && !st.fast:
			st.switchAt, st.next = x.p.clock.at.Add(2*time.Second), true
			if x.s != nil && x.s.relay != "" {
				x.server.switchAt, x.server.next = st.switchAt, true // it follows the order it relays
			}
		case op == opReturn:
			st.switchAt, st.next = x.p.clock.at.Add(500*time.Millisecond), false
		case op == opWindowStart:
			st.pages = true
		case op == opAbort:
			x.closeTarget()
			x.p.committed = 0
		case op == opWindowActivate && x.p.pending && !wasPending:
			x.closeTarget()
			x.pendingFrom, x.deafUntil = x.p.clock.at, x.p.clock.at.Add(4*time.Second)
		}
		if who == 's' && op == opServe && x.s.serving {
			x.s.restarted, x.wasServing = false, true
		}
	}
	if !hit {
		return n, err
	}
	all := append([]byte{}, x.p.rx.Bytes()...)
	done := bytes.Index(all[before:], []byte("TXDONE 0\n")) + len("TXDONE 0\n") + before
	answer := append([]byte{}, all[done:]...)
	switch x.fault {
	case "answer lost":
		x.p.rx.Truncate(done)
	case "answer twice":
		x.p.rx.Write(answer)
	case "answer late":
		x.p.rx.Truncate(done)
		x.late = answer
	case "restart":
		if who == 's' {
			x.closeServer()
			x.s.restarted = true
		} else if x.p.pending {
			x.rollback()
		} else {
			x.closeTarget()
			x.deafUntil = x.p.clock.at.Add(4 * time.Second)
		}
	}
	return n, err
}

type exchangeScenario struct {
	name  string
	depot bool
	build func(t *testing.T) (*exchangeSim, []string)
}

func exchangeScenarios() []exchangeScenario {
	direct := func(change func(p *fakeOTA), extra ...string) func(t *testing.T) (*exchangeSim, []string) {
		return func(t *testing.T) (*exchangeSim, []string) {
			p := newFakeOTA(0x54474732)
			p.image = bytes.Repeat([]byte{0xa7}, 8500)
			p.image[0] = 0xe9
			if change != nil {
				change(p)
			}
			return &exchangeSim{otaPort: p, p: p}, append(nativeArgs(t, p), extra...)
		}
	}
	served := func(relayed bool, extra ...string) func(t *testing.T) (*exchangeSim, []string) {
		return func(t *testing.T) (*exchangeSim, []string) {
			s := newServePort("")
			s.image = bytes.Repeat([]byte{0x5a}, 30000)
			s.image[0] = 0xe9
			s.running, s.capable, s.watchBridge = s.image, true, true
			if relayed {
				s.relay, s.canRelay = s.address, true
			}
			return &exchangeSim{otaPort: s, p: s.fakeOTA, s: s}, append(serveArgs(t, s), extra...)
		}
	}
	return []exchangeScenario{
		{name: "direct", build: direct(nil)},
		{name: "compressed", build: direct(func(p *fakeOTA) { p.inflates = true })},
		{name: "one relay", build: direct(func(p *fakeOTA) { p.relay = "F4MLV-10" })},
		{name: "depot", depot: true, build: direct(nil, "--depot-slot", "1")},
		{name: "discard", build: direct(nil, "--replace-existing")},
		{name: "patch", build: func(t *testing.T) (*exchangeSim, []string) {
			p := newFakeOTA(0x484c5633)
			p.patchRoom, p.signing = 0x1e0000, true
			p.image = bytes.Repeat([]byte{0x6b}, 20000)
			p.image[0] = 0xe9
			copy(p.image[256:], imageBoardMarker+"HLV3")
			p.sha = sha256.Sum256([]byte("running"))
			_, raw, _ := deltaForTest(t, p.image, p.board, p.sha)
			args, dir := nativeArgs(t, p), t.TempDir()
			for name, b := range map[string][]byte{"patch": bytes.Repeat([]byte{0x31, 0x32, 0x33}, 3000), "manifest": raw} {
				if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			return &exchangeSim{otaPort: p, p: p}, append(args, "--manifest", filepath.Join(dir, "manifest"), "--delta-patch", filepath.Join(dir, "patch"), "--depot-slot", "0")
		}},
		{name: "served", build: served(false)},
		{name: "served into depot", depot: true, build: served(false, "--depot-slot", "1")},
		{name: "served by the relay", build: served(true)},
	}
}

func runExchange(x *exchangeSim, args []string) (string, error) {
	x.counts = map[[2]byte]int{}
	x.p.closed, x.p.bridgeOff = false, false
	var out bytes.Buffer
	err := runNative(args, &out, func(string) (otaPort, error) { return x, nil }, x.p.clock)
	return out.String(), err
}

// Orders that no scenario above sends, and the tests that cover them.
var exchangesElsewhere = map[byte]string{
	opReactivate: "validation option only: TestNativeRollbackAndOffline",
	opNetwork:    "read only: TestNativeRollbackAndOffline",
	opRadioState: "rendezvous_test.go", opRendezvous: "rendezvous_test.go",
	opMaintain: "rendezvous_test.go", opRelease: "rendezvous_test.go",
	opServeStatus: "sent after radio silence only: serve_test.go",
	opServeStop:   "operator pause: serve_test.go", opRestart: "operator request: serve_test.go",
	opGroupJoin: "group_test.go", opGroupData: "group_test.go", opGroupParity: "group_test.go",
}

func TestEveryExchangeSurvivesEveryFault(t *testing.T) {
	seen := map[byte]bool{}
	stopped := map[string]int{}
	cases := 0
	for _, scenario := range exchangeScenarios() {
		start := func(t *testing.T) (*exchangeSim, []string) {
			x, args := scenario.build(t)
			x.oldSHA = x.p.sha
			return x, args
		}
		installed := func(x *exchangeSim) error {
			if x.p.pending || !x.p.closed || !x.p.bridgeOff {
				return fmt.Errorf("pending=%v closed=%v bridgeOff=%v", x.p.pending, x.p.closed, x.p.bridgeOff)
			}
			if scenario.depot {
				if x.p.running != 0x10000 || x.p.startDepots[len(x.p.startDepots)-1] != 2 || !bytes.Equal(x.p.received, x.p.image) {
					return fmt.Errorf("depot running=%x slots=%v", x.p.running, x.p.startDepots)
				}
				for _, slot := range x.p.startDepots {
					if slot != 2 {
						return fmt.Errorf("a depot image went to slot %v", x.p.startDepots)
					}
				}
				return nil
			}
			if x.p.running == 0x10000 || x.p.sha != sha256.Sum256(x.p.image) {
				return fmt.Errorf("not installed: running=%x", x.p.running)
			}
			return nil
		}
		x, args := start(t)
		out, err := runExchange(x, args)
		if err == nil {
			err = installed(x)
		}
		if err != nil {
			t.Fatalf("%s without a fault: %v\n%s", scenario.name, err, out)
		}
		for id, count := range x.counts {
			seen[id[1]] = true
			for nth := 1; nth <= count; nth++ {
				if id[1] == opWindowData && nth > 1 && nth < count {
					continue
				}
				for _, fault := range []string{"request lost", "answer lost", "answer twice", "answer late", "restart"} {
					cases++
					name := fmt.Sprintf("%s: %s, station %c, order %d, occurrence %d", scenario.name, fault, id[0], id[1], nth)
					x, args := start(t)
					x.fault, x.who, x.op, x.nth = fault, id[0], id[1], nth
					out, err := runExchange(x, args)
					if err == nil {
						if err = installed(x); err != nil {
							t.Errorf("%s: reported success, but %v", name, err)
						}
						continue
					}
					if fault != "restart" {
						t.Errorf("%s: %v\n%s", name, err, tail(out, 12))
						continue
					}
					stopped[err.Error()]++
					// Stopped: the station must be left on a confirmed
					// firmware, and the same update must then succeed.
					x.p.clock.Sleep(200 * time.Second)
					x.step()
					if x.p.pending || !x.p.closed || !x.p.bridgeOff {
						t.Errorf("%s: left pending or bridged after %v", name, err)
						continue
					}
					if x.p.running != 0x10000 {
						t.Errorf("%s: installed, but reported %v", name, err)
						continue
					}
					if out, err = runExchange(x, args); err == nil {
						err = installed(x)
					}
					if err != nil {
						t.Errorf("%s: second run: %v\n%s", name, err, tail(out, 12))
					}
				}
			}
		}
	}
	t.Logf("%d cases; clean stops after a restart: %v", cases, stopped)

	source, err := os.ReadFile("protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?m)^\s+(op[A-Z]\w+)\s+byte = (\d+)$`).FindAllStringSubmatch(string(source), -1) {
		n, _ := strconv.Atoi(m[2])
		if !seen[byte(n)] && exchangesElsewhere[byte(n)] == "" {
			t.Errorf("%s is in no fault scenario: add one, or name the test that covers it", m[1])
		}
	}
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
