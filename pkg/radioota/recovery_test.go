package radioota

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

// hotPort: the controller refuses to transmit from a given frame on, for a
// while, as with a power amplifier that is too hot.
type hotPort struct {
	otaPort
	clock      *fakeClock
	rx         *bytes.Buffer
	from, seen int
	cooled     time.Duration
	since      time.Time
}

func (h *hotPort) Write(b []byte) (int, error) {
	if strings.HasPrefix(string(b), "TX ") {
		if h.seen++; h.seen >= h.from {
			if h.since.IsZero() {
				h.since = h.clock.at
			}
			if h.clock.at.Sub(h.since) < h.cooled {
				h.rx.WriteString("TXDONE -1\n")
				return len(b), nil
			}
		}
	}
	return h.otaPort.Write(b)
}

func TestControllerThatRefusesToTransmitIsWaitedFor(t *testing.T) {
	for _, from := range []int{1, 3, 20} { // HELLO, profile change, firmware block
		for cooled, ok := range map[time.Duration]bool{40 * time.Second: true, 4 * time.Minute: true, time.Hour: false} {
			x, args := exchangeScenarios()[0].build(t)
			h := &hotPort{otaPort: x, clock: x.p.clock, rx: &x.p.rx, from: from, cooled: cooled}
			x.counts = map[[2]byte]int{}
			var out bytes.Buffer
			err := runNative(args, &out, func(string) (otaPort, error) { return h, nil }, x.p.clock)
			if ok && (err != nil || x.p.running == 0x10000 || x.p.pending) {
				t.Fatalf("frame %d, %v: %v\n%s", from, cooled, err, tail(out.String(), 10))
			}
			if !ok && (err == nil || !strings.Contains(err.Error(), "refused to transmit") || x.p.running != 0x10000) {
				t.Fatalf("frame %d, %v: %v", from, cooled, err)
			}
			if !strings.Contains(out.String(), "controller_tx_refused") {
				t.Fatal("no event")
			}
		}
	}
}

// staleTarget answers a HELLO it has passed with its highest counter.
type staleTarget struct {
	*fakeOTA
	highest uint32
	hellos  []uint32
}

func (s *staleTarget) Write(b []byte) (int, error) {
	if line := strings.TrimSpace(string(b)); strings.HasPrefix(line, "TX ") {
		if raw, _ := hex.DecodeString(line[3:]); raw[4] == opHello {
			n := binary.BigEndian.Uint32(raw[13:17])
			s.hellos = append(s.hellos, n)
			if n <= s.highest {
				s.rx.WriteString("TXDONE 0\n")
				saved := s.committed
				s.committed = s.highest
				s.reply(opHello, statusStaleCounter, n, nil)
				s.committed = saved
				return len(b), nil
			}
		}
	}
	return s.fakeOTA.Write(b)
}

func TestStaleHelloCounterIsResynchronised(t *testing.T) {
	p := newFakeOTA(0x54474732)
	p.image = bytes.Repeat([]byte{0xa7}, 8500)
	p.image[0] = 0xe9
	s := &staleTarget{fakeOTA: p, highest: 1900000000}
	args := nativeArgs(t, p)
	var out bytes.Buffer
	if err := runNative(args, &out, func(string) (otaPort, error) { return s, nil }, p.clock); err != nil {
		t.Fatal(err, out.String())
	}
	if len(s.hellos) < 2 || s.hellos[1] != 1900000001 || strings.Count(out.String(), "counter_resynchronised") != 1 {
		t.Fatal(s.hellos)
	}
	for i, a := range args {
		if a == "--counter-file" {
			if b, _ := os.ReadFile(args[i+1]); !strings.HasPrefix(string(b), "19000000") {
				t.Fatal("counter not saved", string(b))
			}
		}
	}
}

// hotServer stops once with a transmission failure, reported by the station.
type hotServer struct {
	*exchangeSim
	stops int
}

func (h *hotServer) Read(b []byte) (int, error) {
	s := h.s
	if h.stops > 0 && s.serving && s.watching && s.servedPos >= binary.BigEndian.Uint32(s.serveBody[56:60])+4096 {
		h.stops--
		s.reportSeq++
		s.serving = false
		s.committed = s.servedPos
		s.reply(opServeStatus, 0, s.reportSeq, reportBody(serveFailed, serveSendFailed, s.servedPos, uint32(len(s.running)), 3))
	}
	return h.exchangeSim.Read(b)
}

func TestServingStationTooHotToTransmitIsResumed(t *testing.T) {
	for stops, ok := range map[int]bool{1: true, serveResumes: true, serveResumes + 1: false} {
		var sim *hotServer
		for _, scenario := range exchangeScenarios() {
			if scenario.name != "served" {
				continue
			}
			x, args := scenario.build(t)
			x.counts = map[[2]byte]int{}
			sim = &hotServer{x, stops}
			var out bytes.Buffer
			err := runNative(args, &out, func(string) (otaPort, error) { return sim, nil }, x.p.clock)
			if ok && (err != nil || x.p.running == 0x10000 || binary.BigEndian.Uint32(x.s.serveBody[56:60]) == 0) {
				t.Fatalf("%d stops: %v\n%s", stops, err, tail(out.String(), 12))
			}
			if !ok && (err == nil || !strings.Contains(err.Error(), "failure 2") || x.p.running != 0x10000) {
				t.Fatalf("%d stops: %v", stops, err)
			}
			if n := strings.Count(out.String(), `"event":"serve_interrupted"`); n != min(stops, serveResumes) {
				t.Fatal(n)
			}
		}
	}
}
