package radioota

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// LocalSF is the controller's saved RX and TX spreading factors.
type LocalSF struct {
	RX  int `json:"rx_sf"`
	TX  int `json:"tx_sf"`
	Min int `json:"min_sf"`
	Max int `json:"max_sf"`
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
	query := "LOCALSF " + station + " ?"
	read := func(command string, repeat bool) (LocalSF, bool, error) {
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
					next = clock.Now().Add(time.Second)
				}
			}
			line, err := b.line()
			if err != nil {
				return LocalSF{}, false, err
			}
			if !strings.HasPrefix(line, "LOCALSF ") {
				continue
			}
			switch line {
			case "LOCALSF RESTARTING":
				if !repeat {
					return LocalSF{}, true, nil
				}
				continue
			case "LOCALSF WRONG_STATION":
				return LocalSF{}, false, fmt.Errorf("this USB port is not controller %s", station)
			case "LOCALSF BUSY":
				return LocalSF{}, false, fmt.Errorf("controller has an OTA or an unconfirmed radio change")
			case "LOCALSF INVALID_SF", "LOCALSF SAVE_FAILED":
				return LocalSF{}, false, fmt.Errorf("controller refused the radio change (%s)", strings.TrimPrefix(line, "LOCALSF "))
			}
			fields := strings.Fields(line)
			if len(fields) != 6 || fields[1] != station {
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
			return got, false, nil
		}
		return LocalSF{}, false, fmt.Errorf("no reply to the local radio command. Check the USB port and firmware support")
	}
	current, _, err := read(query, true)
	if err != nil || want == nil {
		return current, err
	}
	if want.RX < current.Min || want.RX > current.Max || want.TX < current.Min || want.TX > current.Max {
		return LocalSF{}, fmt.Errorf("both spreading factors must be between %d and %d for this controller", current.Min, current.Max)
	}
	if want.RX == current.RX && want.TX == current.TX {
		return current, nil
	}
	_, restarting, err := read(fmt.Sprintf("LOCALSF %s %d %d", station, want.RX, want.TX), false)
	if err != nil {
		return LocalSF{}, err
	}
	if restarting {
		// Let the console reboot before issuing another command. The device may
		// take several more seconds to join Wi-Fi during boot.
		clock.Sleep(2 * time.Second)
	}
	got, _, err := read(query, true)
	if err != nil {
		return LocalSF{}, fmt.Errorf("radio change sent, readback failed: %w", err)
	}
	if got.RX != want.RX || got.TX != want.TX {
		return LocalSF{}, fmt.Errorf("controller did not report requested RX/TX values")
	}
	return got, nil
}
