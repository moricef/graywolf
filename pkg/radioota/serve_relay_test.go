package radioota

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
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

func TestServingStationMustBeTheOnlyRelay(t *testing.T) {
	for name, c := range map[string]struct {
		via   string
		chain []Hop
		want  string
	}{
		"direct":       {},
		"same station": {via: "GENATX"},
		"other relay":  {via: "OTHER", want: "only relay"},
		"second relay": {via: "GENATX", chain: []Hop{{Callsign: "THIRD", Recipient: "THIRD"}}, want: "only relay"},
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
			if !strings.Contains(line, "--serve-from GENATX") || strings.Contains(line, "--via GENATX") != (c.via != "") {
				t.Fatal(line)
			}
		})
	}
}
