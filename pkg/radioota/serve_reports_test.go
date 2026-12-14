package radioota

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func reportBody(state, failure byte, position, total, repairs uint32) []byte {
	b := []byte{state, failure}
	for _, n := range []uint32{position, total, repairs} {
		b = append(b, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	return b
}

func TestServeReports(t *testing.T) {
	for _, mode := range []string{"normal", "old-bridge", "old-server", "lost", "gap", "pause", "restart", "failure", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			s := newServePort("")
			s.image = bytes.Repeat([]byte{0x5a}, 60000)
			s.image[0] = 0xe9
			s.running = s.image
			s.capable = mode != "old-server"
			s.watchBridge = mode != "old-bridge"
			s.reportMode = mode
			if mode == "pause" {
				s.pauseAt = 4096
			}
			if mode == "restart" {
				s.restartAt = 4096
			}
			var out bytes.Buffer
			err := runNative(serveArgs(t, s), &out, func(string) (otaPort, error) { return s, nil }, s.clock)
			log := out.String()
			watching := s.capable && s.watchBridge
			if watching != (len(s.serveBody) == 65) || watching != strings.Contains(log, "serve_watching") {
				t.Fatal("negotiation", len(s.serveBody), err)
			}
			if mode == "pause" || mode == "restart" || mode == "failure" || mode == "corrupt" {
				if err == nil || s.pending || s.fakeOTA.running != 0x10000 {
					t.Fatal("unexpected success or activation", err)
				}
				switch mode {
				case "pause":
					if !errors.Is(err, errOperatorPause) || !s.stopped {
						t.Fatal("pause", err)
					}
				case "restart":
					if !s.restarted {
						t.Fatal("restart", err)
					}
				case "failure":
					if !strings.Contains(err.Error(), "failure 3") {
						t.Fatal(err)
					}
				case "corrupt":
					if !strings.Contains(err.Error(), "image verification failed") {
						t.Fatal(err)
					}
				}
				return
			}
			if err != nil || !strings.Contains(log, "radio_confirmed") {
				t.Fatal("transfer", err)
			}
			if mode == "lost" || mode == "gap" {
				if strings.Count(log, "serve_watching") != 2 || strings.Count(log, "serve_follow_fast") != 1 || !strings.Contains(log, `"report":15`) || s.pages != 1 {
					t.Fatal("expected one signed page ACK, a return to WATCH and the terminal report", s.pages, log)
				}
			}
			if mode == "normal" && (!strings.Contains(log, `"repairs":3`) || !strings.Contains(log, `"report":16`) || strings.Contains(log, "serve_follow_fast")) {
				t.Fatal("missing reports, repairs or terminal status")
			}
		})
	}
}
func TestServeReportValidation(t *testing.T) {
	s := newServePort("")
	s.nonce = [8]byte{1}
	server := nativeEngine{key: s.key, source: s.source, target: s.name, nonce: s.nonce}
	line := func(seq uint32, body []byte) string {
		s.reply(opServeStatus, 0, seq, body)
		text := strings.TrimSpace(s.rx.String())
		s.rx.Reset()
		return text
	}
	valid := reportBody(1, 0, 4096, 9000, 3)
	good := line(2, valid)
	if _, ok := server.report(good, 1, 4096, 9000, 3); !ok {
		t.Fatal("valid signed report rejected")
	}
	badTag := good[:len(good)-1] + "0"
	if badTag == good {
		badTag = good[:len(good)-1] + "1"
	}
	for _, invalid := range []string{
		line(1, valid), line(2, reportBody(1, 0, 0, 9000, 3)), line(2, reportBody(1, 0, 4097, 9000, 3)), line(2, reportBody(1, 0, 4096, 9001, 3)),
		line(2, reportBody(1, 0, 4096, 9000, 1)), line(2, reportBody(serveDone, 0, 4096, 9000, 3)), line(2, reportBody(serveFailed, 0, 4096, 9000, 3)),
		badTag, good[:len(good)-10],
	} {
		if _, ok := server.report(invalid, 1, 4096, 9000, 3); ok {
			t.Fatal("accepted invalid report", invalid)
		}
	}
	server.nonce[0]++
	if _, ok := server.report(good, 1, 4096, 9000, 3); ok {
		t.Fatal("accepted previous session")
	}
}
