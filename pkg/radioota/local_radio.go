package radioota

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// LocalSF is the controller's saved RX and TX settings. Firmware with only
// LOCALSF leaves the frequency and coding rate fields empty.
type LocalSF struct {
	RX          int `json:"rx_sf"`
	TX          int `json:"tx_sf"`
	Min         int `json:"min_sf"`
	Max         int `json:"max_sf"`
	RXFrequency int `json:"rx_frequency_hz,omitempty"`
	TXFrequency int `json:"tx_frequency_hz,omitempty"`
	RXCR        int `json:"rx_cr,omitempty"`
	TXCR        int `json:"tx_cr,omitempty"`
}

func ReadLocalSF(ctx context.Context, port, station string, want *LocalSF) (LocalSF, error) {
	return localSF(ctx, port, station, want, openOTAPort, wallClock{})
}

func localSF(ctx context.Context, port, station string, want *LocalSF, open func(string) (otaPort, error), clock engineClock) (LocalSF, error) {
	if !address.MatchString(station) {
		return LocalSF{}, fmt.Errorf("invalid local controller callsign")
	}
	dev, err := open(port)
	if err != nil {
		return LocalSF{}, err
	}
	defer dev.Close()
	if err = dev.SetReadTimeout(100 * time.Millisecond); err != nil {
		return LocalSF{}, err
	}
	if err = dev.ResetInputBuffer(); err != nil {
		return LocalSF{}, err
	}
	b := &bridge{port: dev, clock: clock}
	query := "LOCALRADIO " + station + " ?"
	legacyQuery := "LOCALSF " + station + " ?"
	read := func(command string, repeat, discover bool) (LocalSF, bool, error) {
		end := clock.Now().Add(35 * time.Second)
		next := time.Time{}
		for clock.Now().Before(end) {
			if err := ctx.Err(); err != nil {
				return LocalSF{}, false, err
			}
			if !clock.Now().Before(next) {
				if err := b.write(command + "\n"); err != nil {
					return LocalSF{}, false, err
				}
				next = end
				if repeat {
					if discover {
						if err := b.write(legacyQuery + "\n"); err != nil {
							return LocalSF{}, false, err
						}
					}
					next = clock.Now().Add(time.Second)
				}
			}
			line, err := b.line()
			if err != nil {
				return LocalSF{}, false, err
			}
			op, status, ok := strings.Cut(line, " ")
			expectedOp, _, _ := strings.Cut(command, " ")
			if !ok || (op != expectedOp && !(discover && op == "LOCALSF")) {
				continue
			}
			switch status {
			case "RESTARTING":
				if !repeat {
					return LocalSF{}, true, nil
				}
				continue
			case "WRONG_STATION":
				return LocalSF{}, false, fmt.Errorf("this USB port is not controller %s", station)
			case "BUSY":
				return LocalSF{}, false, fmt.Errorf("controller has an OTA or an unconfirmed radio change")
			case "INVALID_SF", "INVALID_PROFILE", "SAVE_FAILED":
				return LocalSF{}, false, fmt.Errorf("controller refused the radio change (%s)", status)
			}
			if !repeat {
				continue
			} // a leftover read reply is not a save acknowledgement
			fields := strings.Fields(line)
			if ((op == "LOCALRADIO" && len(fields) != 10) || (op == "LOCALSF" && len(fields) != 6)) || fields[1] != station {
				continue
			}
			var got LocalSF
			for i, dst := range []*int{&got.RX, &got.TX, &got.Min, &got.Max} {
				n, err := strconv.Atoi(fields[2+i])
				if err != nil || n < 5 || n > 12 {
					return LocalSF{}, false, fmt.Errorf("invalid controller SF reply")
				}
				*dst = n
			}
			if got.Min > got.Max {
				return LocalSF{}, false, fmt.Errorf("invalid controller SF range")
			}
			if op == "LOCALRADIO" {
				for i, dst := range []*int{&got.RXFrequency, &got.TXFrequency, &got.RXCR, &got.TXCR} {
					n, err := strconv.Atoi(fields[6+i])
					if err != nil {
						return LocalSF{}, false, fmt.Errorf("invalid controller radio profile")
					}
					*dst = n
				}
				if !got.validFrequencyCR() {
					return LocalSF{}, false, fmt.Errorf("invalid controller frequencies or coding rates")
				}
			}
			return got, false, nil
		}
		return LocalSF{}, false, fmt.Errorf("no reply to the local radio command. Check the USB port and firmware support")
	}
	current, _, err := read(query, true, true)
	if err != nil || want == nil {
		return current, err
	}
	if want.RX < current.Min || want.RX > current.Max || want.TX < current.Min || want.TX > current.Max {
		return LocalSF{}, fmt.Errorf("both spreading factors must be between %d and %d for this controller", current.Min, current.Max)
	}
	profileRequested := want.RXFrequency != 0 || want.TXFrequency != 0 || want.RXCR != 0 || want.TXCR != 0
	command := fmt.Sprintf("LOCALSF %s %d %d", station, want.RX, want.TX)
	if profileRequested {
		if current.RXFrequency == 0 {
			return LocalSF{}, fmt.Errorf("controller firmware supports SF only; update it for frequency and coding rate")
		}
		if !want.validFrequencyCR() {
			return LocalSF{}, fmt.Errorf("provide both frequencies in Hz and both coding rates from 5 to 8")
		}
		if !want.validSpacing() {
			return LocalSF{}, fmt.Errorf("receive and transmit frequencies must be equal or at least 125 kHz apart: the controller resets a closer transmit frequency at startup")
		}
		command = fmt.Sprintf("LOCALRADIO %s %d %d %d %d %d %d", station, want.RX, want.TX, want.RXFrequency, want.TXFrequency, want.RXCR, want.TXCR)
	}
	if current.matches(*want, profileRequested) {
		return current, nil
	}
	_, restarting, err := read(command, false, false)
	if err != nil {
		return LocalSF{}, err
	}
	if restarting {
		// Let the console reboot before issuing another command. The device may
		// take several more seconds to join Wi-Fi during boot.
		clock.Sleep(2 * time.Second)
	}
	if current.RXFrequency == 0 {
		query = legacyQuery
	}
	got, _, err := read(query, true, false)
	if err != nil {
		return LocalSF{}, fmt.Errorf("radio change sent, readback failed: %w", err)
	}
	if !got.matches(*want, profileRequested) {
		return LocalSF{}, fmt.Errorf("controller did not report requested RX/TX values")
	}
	return got, nil
}

func (p LocalSF) validFrequencyCR() bool {
	return p.RXFrequency >= 137000000 && p.RXFrequency <= 1020000000 &&
		p.TXFrequency >= 137000000 && p.TXFrequency <= 1020000000 &&
		p.RXCR >= 5 && p.RXCR <= 8 && p.TXCR >= 5 && p.TXCR <= 8
}

// validSpacing mirrors the firmware's startup check, which replaces a transmit
// frequency less than 125 kHz away from the receive frequency.
func (p LocalSF) validSpacing() bool {
	gap := p.TXFrequency - p.RXFrequency
	return gap == 0 || gap >= 125000 || gap <= -125000
}

func (p LocalSF) matches(want LocalSF, profile bool) bool {
	return p.RX == want.RX && p.TX == want.TX && (!profile ||
		p.RXFrequency == want.RXFrequency && p.TXFrequency == want.TXFrequency &&
			p.RXCR == want.RXCR && p.TXCR == want.TXCR)
}
