package radioota

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// The target hears only the serving station, which relays the signed orders
// and sends the image from its own flash.
func TestServedThroughTheRelayingStation(t *testing.T) {
	for _, mode := range []string{"plain", "reports", "gap", "pause", "old-firmware", "other-image", "serve-fails"} {
		t.Run(mode, func(t *testing.T) {
			fail := ""
			if mode == "other-image" || mode == "serve-fails" {
				fail = mode
			}
			s := newServePort(fail)
			s.relay = s.address
			s.canRelay = mode != "old-firmware"
			s.capable = mode == "reports" || mode == "gap"
			s.watchBridge = s.capable
			s.reportMode = mode
			s.image = bytes.Repeat([]byte{0x5a}, 60000)
			s.image[0] = 0xe9
			s.running = s.image
			if mode == "pause" {
				s.pauseAt = 4096
			}
			var out bytes.Buffer
			err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
			log := out.String()
			if len(s.dataOffsets) != 0 || s.direct != 0 {
				t.Fatal("controller blocks, direct frames", len(s.dataOffsets), s.direct)
			}
			if bytes.Contains(s.serverOps, []byte{opPrepare}) {
				t.Fatal("the serving station follows the profile change it relays")
			}
			switch mode {
			case "plain", "reports", "gap":
				if err != nil || !bytes.Equal(s.received, s.image) || s.pending || !strings.Contains(log, "post_install_verified") {
					t.Fatal(err, log)
				}
				if s.capable != (len(s.serveBody) == 65) || strings.Count(log, "serve_progress") < 3 {
					t.Fatal("reports or progress", len(s.serveBody))
				}
				return
			case "pause":
				if !errors.Is(err, errOperatorPause) || !s.stopped {
					t.Fatal(err, s.stopped)
				}
			case "old-firmware":
				if err == nil || !strings.Contains(err.Error(), "update its firmware") {
					t.Fatal(err)
				}
				if s.manifestCount != 0 || bytes.Contains(s.ops, []byte{opPrepare}) {
					t.Fatal("the target must be left untouched")
				}
			case "other-image":
				if err == nil || !strings.Contains(err.Error(), "does not run this image") {
					t.Fatal(err)
				}
			case "serve-fails":
				if err == nil || !strings.Contains(err.Error(), "failure 3") {
					t.Fatal(err)
				}
			}
			if s.pending || s.fakeOTA.running != 0x10000 {
				t.Fatal("no activation after an interrupted serve")
			}
		})
	}
}

func TestServingStationMustBeTheLastRelay(t *testing.T) {
	for name, c := range map[string]struct {
		via   string
		chain []Hop
		want  string
		line  string
	}{
		"direct":       {},
		"same station": {via: "GENATX"},
		"other relay":  {via: "OTHER", want: "next to the target"},
		"second relay": {via: "GENATX", chain: []Hop{{Callsign: "THIRD", Recipient: "THIRD"}}, want: "next to the target"},
		"last relay":   {via: "THIRD", chain: []Hop{{Callsign: "GENATX", Recipient: "GENATX"}}, line: "--via THIRD"},
	} {
		t.Run(name, func(t *testing.T) {
			started := make(chan []string, 1)
			s := New(t.TempDir(), func(a []string, _ io.Writer) error { started <- a; return errors.New("stop") })
			s.SetStationKeyResolver(func(string) (string, string, error) { return "GENATX", secret, nil })
			cfg := settings()
			cfg.Via, cfg.Chain = c.via, c.chain
			if c.via != "" {
				cfg.RelayRecipient, cfg.RouteSecret = c.via, secret
			}
			if err := s.Save("BALEST", cfg); err != nil {
				t.Fatal(err)
			}
			_, err := s.Start("BALEST", "F4MLV-2", "F4MLV-16", secret, image(), Options{ExpectedVersion: "4.0.2RXT-OTA-B", ServeFrom: "GENATX", PrepareRoute: true})
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			line := strings.Join(<-started, " ")
			wait(t, s, "BALEST")
			if !strings.Contains(line, "--serve-from GENATX") || !strings.Contains(line, c.line) || strings.Contains(line, "--via GENATX") != (c.via == "GENATX") {
				t.Fatal(line)
			}
		})
	}
}

// chainPort: controller > F4MLV-10 > F4MLV-11 (serves) > target. The
// preparation commands and the transfer share one simulated target.
type chainPort struct {
	*servePort
	prep    *preparedPort
	expires bool // the target closes its session before WINDOW_FINISH
	heard   time.Time
}

func (c *chainPort) Write(b []byte) (int, error) {
	if bytes.HasPrefix(b, []byte("TXRAW ")) {
		return c.prep.Write(b)
	}
	if c.expires && bytes.HasPrefix(b, []byte("TX ")) {
		if raw, err := hex.DecodeString(strings.TrimSpace(string(b[3:]))); err == nil && raw[17] == opWindowFinish {
			c.expires, c.sessionClosed = false, true
		}
	}
	if raw, err := hex.DecodeString(strings.TrimSpace(strings.TrimPrefix(string(b), "TX "))); err == nil && len(raw) > 48 && !c.fast && !c.serving {
		// Two relays at SF12: 13 s each way. A session idle for 60 s is closed.
		c.clock.Sleep(13 * time.Second)
		if bytes.Equal(raw[40:48], identity(c.target)) {
			if raw[17] != opHello && c.clock.at.Sub(c.heard) > time.Minute {
				c.sessionClosed = true
			}
			c.heard = c.clock.at
		}
		n, err := c.servePort.Write(b)
		c.clock.Sleep(13 * time.Second)
		return n, err
	}
	return c.servePort.Write(b)
}

func TestServedBehindOtherRelays(t *testing.T) {
	for mode, want := range map[string]string{
		"reports": "", "gap": "", "late-finish": "", "silent-end": "",
		"pause": "paused", "restart": "restarted on request", "failure": "failure 3",
		"lost": "not heard for ten minutes", "deaf": "each of them needs firmware", "old-controller": "USB controller needs firmware",
	} {
		t.Run(mode, func(t *testing.T) {
			s := newServePort("")
			prep := preparedFake(0x54474732, "F4MLV-10")
			prep.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
			prep.image = bytes.Repeat([]byte{0x5a}, 60000)
			prep.image[0] = 0xe9
			s.fakeOTA, s.running, s.name, s.address = prep.fakeOTA, prep.image, "F4MLV-11", "F4MLV-11"
			s.chained, s.canRelay, s.capable, s.watchBridge = true, true, true, true
			s.watchRoute, s.reportMode = mode != "old-controller", mode
			switch mode {
			case "pause":
				s.pauseAt = 4096
			case "restart":
				s.restartAt = 4096
			case "deaf":
				s.fail = mode
			}
			port := &chainPort{servePort: s, prep: prep, expires: mode == "late-finish"}
			args := append(serveArgs(t, s), "--prepare-route", "--recipient", prep.rfTarget, "--relay-recipient", prep.rfRelay, "--chain", "F4MLV-11:RELAYY")
			if mode == "silent-end" {
				// Every report is lost; the station then answers, idle, that it is done.
				s.reportMode = "lost"
				s.clock.onSleep = func(time.Duration) {
					if s.serving && s.clock.at.Sub(s.started) > 5*time.Minute {
						s.serving, s.polls, s.servedPos = false, 9, uint32(len(s.running))
						copy(s.fakeOTA.received, s.running)
						s.fakeOTA.committed = s.servedPos
					}
				}
			}
			var out bytes.Buffer
			err := runNative(args, &out, func(string) (otaPort, error) { return port, nil }, s.clock, preparationConfig{Signer: prep.sign})
			log := out.String()
			if len(s.dataOffsets) != 0 || s.direct != 0 {
				t.Fatal("controller blocks, direct frames", len(s.dataOffsets), s.direct)
			}
			if want == "" {
				if err != nil || !bytes.Equal(s.received, s.image) || !strings.Contains(log, "post_install_verified") {
					t.Fatal(err, log)
				}
				if strings.Contains(log, "serve_follow_fast") || s.serveBody[64] < 5 {
					t.Fatal("the controller cannot follow on the transfer profile here", s.serveBody[64])
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(err, log)
			}
			if mode == "pause" && !s.stopped || mode == "restart" && !s.restarted {
				t.Fatal("the serving station did not get the order")
			}
			if (mode == "deaf" || mode == "old-controller") && bytes.Contains(s.ops, []byte{opPrepare}) {
				t.Fatal("the target must be left untouched")
			}
			if s.pending || s.fakeOTA.running != 0x10000 {
				t.Fatal("no activation after an interrupted serve")
			}
		})
	}
}

// The serving station keeps the image compressed: it goes as such when the
// target reads it, and decoded otherwise.
func TestServedFromACompressedDepot(t *testing.T) {
	for mode, compressed := range map[string]bool{"compressed": true, "old-target": false, "plain-depot": false, "other-image": false, "no-depot": false, "relays": true, "deaf-relay": false} {
		t.Run(mode, func(t *testing.T) {
			s := newServePort("")
			s.image = mixedImage(60000)
			var port otaPort = s
			args := func() []string { return serveArgs(t, s) }
			if mode == "relays" || mode == "deaf-relay" {
				s.depotSilent = mode == "deaf-relay"
				prep := preparedFake(0x54474732, "F4MLV-10")
				prep.chainRF = map[string]string{"RELAYY": "F4MLV-11"}
				prep.image = s.image
				s.fakeOTA, s.name, s.address = prep.fakeOTA, "F4MLV-11", "F4MLV-11"
				s.chained, s.canRelay, s.capable, s.watchBridge, s.watchRoute, s.reportMode = true, true, true, true, true, "reports"
				port = &chainPort{servePort: s, prep: prep, expires: true}
				args = func() []string {
					return append(serveArgs(t, s), "--prepare-route", "--recipient", prep.rfTarget, "--relay-recipient", prep.rfRelay, "--chain", "F4MLV-11:RELAYY")
				}
			}
			container, err := deflatePages(s.image)
			if err != nil {
				t.Fatal(err)
			}
			s.running, s.inflates, s.hasDepot = s.image, mode != "old-target", mode != "no-depot"
			if mode != "plain-depot" && mode != "no-depot" {
				s.container = container
			}
			if mode == "other-image" {
				s.depotSHA = bytes.Repeat([]byte{1}, 32)
			}
			signer := preparationConfig{}
			if c, ok := port.(*chainPort); ok {
				signer.Signer = c.prep.sign
			}
			var out bytes.Buffer
			if err := runNative(args(), &out, func(string) (otaPort, error) { return port, nil }, s.clock, signer); err != nil {
				t.Fatal(err, out.String())
			}
			want := s.image
			if compressed {
				want = container
			}
			log := out.String()
			if !bytes.Equal(s.received, want) || int(binary.BigEndian.Uint32(s.serveBody[16:20])) != len(want) || s.activateOffset != uint32(len(want)) {
				t.Fatal("served stream", len(s.received), len(want), s.activateOffset)
			}
			if strings.Contains(log, `"event":"compressed"`) != compressed || strings.Contains(log, "compression_refused") != (mode == "old-target") || !strings.Contains(log, "post_install_verified") || strings.Contains(log, "serve_depot_unanswered") != (mode == "deaf-relay") {
				t.Fatal(log)
			}
		})
	}
}
