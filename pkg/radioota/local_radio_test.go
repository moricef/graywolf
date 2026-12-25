package radioota

import (
	"context"
	"strings"
	"testing"
)

type localSFFake struct {
	*fakeOTA
	queries, saves              int
	wrongStation, wrongReadback bool
}

func (p *localSFFake) Write(b []byte) (int, error) {
	switch string(b) {
	case "LOCALRADIO F4MLV-2 ?\n":
		// Legacy USB firmware understands LOCALSF only.
	case "LOCALSF F4MLV-2 ?\n":
		p.queries++
		switch {
		case p.wrongStation:
			p.rx.WriteString("LOCALSF WRONG_STATION\n")
		case p.saves == 0 || p.wrongReadback:
			p.rx.WriteString("LOCALSF F4MLV-2 12 12 7 12\n")
		default:
			p.rx.WriteString("LOCALSF F4MLV-2 12 7 7 12\n")
		}
	case "LOCALSF F4MLV-2 12 7\n":
		p.saves++
		p.rx.WriteString("LOCALSF RESTARTING\n")
	default:
		panic("unexpected command " + string(b))
	}
	return len(b), nil
}

type localProfileFake struct {
	*fakeOTA
	saved bool
}

func (p *localProfileFake) Write(b []byte) (int, error) {
	switch string(b) {
	case "LOCALRADIO F4MLV-2 ?\n":
		if p.saved {
			p.rx.WriteString("LOCALRADIO F4MLV-2 12 12 7 12 433775000 434100000 5 6\n")
		} else {
			p.rx.WriteString("LOCALRADIO F4MLV-2 12 12 7 12 433775000 433775000 5 5\n")
		}
	case "LOCALSF F4MLV-2 ?\n":
		p.rx.WriteString("LOCALSF F4MLV-2 12 12 7 12\n")
	case "LOCALRADIO F4MLV-2 12 12 433775000 434100000 5 6\n":
		p.saved = true
		p.rx.WriteString("LOCALRADIO RESTARTING\n")
	default:
		panic("unexpected command " + string(b))
	}
	return len(b), nil
}

func TestLocalRadioProfileKeepsSeparateFrequencyAndCodingRate(t *testing.T) {
	p := &localProfileFake{fakeOTA: newFakeOTA(0x54474732)}
	want := &LocalSF{RX: 12, TX: 12, RXFrequency: 433775000, TXFrequency: 434100000, RXCR: 5, TXCR: 6}
	got, err := localSF(context.Background(), "test", "F4MLV-2", want, func(string) (otaPort, error) { return p, nil }, p.clock)
	if err != nil || !p.saved || !got.matches(*want, true) {
		t.Fatalf("profile=%+v saved=%t err=%v", got, p.saved, err)
	}
}

func TestLocalRadioRefusesFrequenciesTheFirmwareWouldReset(t *testing.T) {
	for _, tx := range []int{433775001, 433899999, 433650001} {
		p := &localProfileFake{fakeOTA: newFakeOTA(0x54474732)}
		want := &LocalSF{RX: 12, TX: 12, RXFrequency: 433775000, TXFrequency: tx, RXCR: 5, TXCR: 5}
		_, err := localSF(context.Background(), "test", "F4MLV-2", want, func(string) (otaPort, error) { return p, nil }, p.clock)
		if err == nil || !strings.Contains(err.Error(), "125 kHz") || p.saved {
			t.Fatalf("tx=%d saved=%t err=%v", tx, p.saved, err)
		}
	}
	for _, tx := range []int{433775000, 433900000, 433650000} {
		if !(LocalSF{RXFrequency: 433775000, TXFrequency: tx}).validSpacing() {
			t.Fatalf("refused valid transmit frequency %d", tx)
		}
	}
}

func TestLocalSFWritesOnlyAfterMatchingStationAndReadsBack(t *testing.T) {
	for _, name := range []string{"change", "wrong station", "wrong readback", "range", "read"} {
		t.Run(name, func(t *testing.T) {
			p := &localSFFake{fakeOTA: newFakeOTA(0x54474732)}
			want := &LocalSF{RX: 12, TX: 7}
			var errorText string
			expectedSaves := 1
			switch name {
			case "wrong station":
				p.wrongStation = true
				errorText = "not controller"
				expectedSaves = 0
			case "wrong readback":
				p.wrongReadback = true
				errorText = "requested RX/TX"
			case "range":
				want.TX = 5
				errorText = "between 7 and 12"
				expectedSaves = 0
			case "read":
				want = nil
				expectedSaves = 0
			}
			got, err := localSF(context.Background(), "test", "F4MLV-2", want, func(string) (otaPort, error) { return p, nil }, p.clock)
			if p.saves != expectedSaves || !p.closed {
				t.Fatalf("writes=%d closed=%t", p.saves, p.closed)
			}
			if errorText != "" {
				if err == nil || !strings.Contains(err.Error(), errorText) {
					t.Fatalf("expected %q, got %v", errorText, err)
				}
				return
			}
			expectedTX := 7
			if want == nil {
				expectedTX = 12
			}
			if err != nil || got.RX != 12 || got.TX != expectedTX || p.queries != expectedSaves+1 {
				t.Fatalf("state=%+v queries=%d err=%v", got, p.queries, err)
			}
		})
	}
}
