//go:build linux && !android

package blegatt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/godbus/dbus/v5"
)

// A characteristic with the correct UUID on a different radio must never
// become the TX endpoint, even if the selected device is missing one.
func TestSelectRadioDataCharacteristics(t *testing.T) {
	for _, p := range []profile{kissProfile, bl1Profile, tnc2Profile} {
		t.Run(p.service, func(t *testing.T) {
			device := dbus.ObjectPath("/hci0/device")
			service := dbus.ObjectPath("/hci0/device/service")
			v := dbus.MakeVariant
			o := objects{service: {bluez + ".GattService1": {"UUID": v(p.service), "Device": v(device)}},
				"/rx": {char: {"UUID": v(p.notify), "Service": v(service), "Flags": v([]string{"notify"})}},
				"/tx": {char: {"UUID": v(p.write), "Service": v(service), "Flags": v([]string{"write-without-response", "write"})}}}
			rx, tx, mode := findChars(o, device, p)
			if rx != "/rx" || tx != "/tx" || mode != "request" {
				t.Fatalf("selected %s %s %s", rx, tx, mode)
			}
			o["/tx"][char]["Service"] = v(dbus.ObjectPath("/other/service"))
			if _, tx, _ := findChars(o, device, p); tx != "" {
				t.Fatalf("selected another radio: %s", tx)
			}
		})
	}
}

func TestSelectFallsBackToWriteWithoutResponse(t *testing.T) {
	device := dbus.ObjectPath("/hci0/device")
	service := dbus.ObjectPath("/hci0/device/service")
	v := dbus.MakeVariant
	o := objects{service: {bluez + ".GattService1": {"UUID": v(kissProfile.service), "Device": v(device)}},
		"/rx": {char: {"UUID": v(kissProfile.notify), "Service": v(service), "Flags": v([]string{"notify"})}},
		"/tx": {char: {"UUID": v(kissProfile.write), "Service": v(service), "Flags": v([]string{"write-without-response"})}}}
	if rx, tx, mode := findChars(o, device, kissProfile); rx != "/rx" || tx != "/tx" || mode != "command" {
		t.Fatalf("selected %s %s %s", rx, tx, mode)
	}
	// Without a notifying RX characteristic the service is unusable.
	o["/rx"][char]["Flags"] = v([]string{"read"})
	if rx, tx, mode := findChars(o, device, kissProfile); rx != "" || tx != "" || mode != "" {
		t.Fatalf("half service selected: %s %s %s", rx, tx, mode)
	}
}

func TestDevicePathMatchesAddressIgnoringCase(t *testing.T) {
	o := objects{
		"/hci0/dev_other": {dev: {"Address": dbus.MakeVariant("11:22:33:44:55:66")}},
		"/hci0/dev_radio": {dev: {"Address": dbus.MakeVariant("AA:BB:CC:DD:EE:0F")}},
	}
	if p := devicePath(o, "aa:bb:cc:dd:ee:0f"); p != "/hci0/dev_radio" {
		t.Fatalf("path %q", p)
	}
	if p := devicePath(o, "aa:bb:cc:dd:ee:00"); p != "" {
		t.Fatalf("unknown radio matched %q", p)
	}
}

func TestOpenRejectsMalformedEndpoint(t *testing.T) {
	for _, e := range []string{"ble://", "ble://radio", "ble://AA:BB:CC:DD:EE:FF:00:11"} {
		if _, err := Open(context.Background(), e, false); err == nil || !strings.Contains(err.Error(), "ble://AA:BB") {
			t.Fatalf("%s: %v", e, err)
		}
	}
}

func testLink() (*link, *[][]byte, *int) {
	var writes [][]byte
	released := 0
	l := &link{device: "/hci0/dev", rx: "/hci0/dev/rx", stop: make(chan struct{}), chunks: make(chan []byte, 2)}
	l.writeValue = func(_ context.Context, b []byte) error {
		writes = append(writes, append([]byte(nil), b...))
		return nil
	}
	l.release = func(context.Context) { released++ }
	return l, &writes, &released
}

func changed(path dbus.ObjectPath, m map[string]dbus.Variant) *dbus.Signal {
	return &dbus.Signal{Path: path, Body: []interface{}{char, m, []string{}}}
}

func TestReceiveStreamsRadioNotificationsUntilDisconnect(t *testing.T) {
	l, _, _ := testLink()
	signals := make(chan *dbus.Signal, 8)
	signals <- changed("/hci0/dev/other", map[string]dbus.Variant{"Value": dbus.MakeVariant([]byte("x"))})
	signals <- changed(l.rx, map[string]dbus.Variant{"Value": dbus.MakeVariant([]byte("abc"))})
	signals <- changed(l.rx, map[string]dbus.Variant{"Notifying": dbus.MakeVariant(true)})
	signals <- changed(l.rx, map[string]dbus.Variant{"Value": dbus.MakeVariant([]byte("de"))})
	signals <- changed(l.device, map[string]dbus.Variant{"Connected": dbus.MakeVariant(false)})
	go l.receive(signals)
	got, err := io.ReadAll(iotest.OneByteReader(l))
	if err != nil || string(got) != "abcde" {
		t.Fatalf("read %q: %v", got, err)
	}
}

// A reader that falls behind must end the link, not silently lose bytes
// inside a KISS frame.
func TestReceiveEndsLinkWhenReaderFallsBehind(t *testing.T) {
	l, _, _ := testLink()
	signals := make(chan *dbus.Signal, 8)
	for _, b := range []string{"1", "2", "3"} {
		signals <- changed(l.rx, map[string]dbus.Variant{"Value": dbus.MakeVariant([]byte(b))})
	}
	l.receive(signals)
	got, err := io.ReadAll(l)
	if err != nil || string(got) != "12" {
		t.Fatalf("read %q: %v", got, err)
	}
}

func TestWriteSplitsIntoDefaultMTUChunks(t *testing.T) {
	l, writes, _ := testLink()
	p := bytes.Repeat([]byte{0xc0}, 45)
	if n, err := l.Write(p); n != 45 || err != nil {
		t.Fatalf("wrote %d: %v", n, err)
	}
	if len(*writes) != 3 || len((*writes)[0]) != 20 || len((*writes)[1]) != 20 || len((*writes)[2]) != 5 {
		t.Fatalf("chunks %v", *writes)
	}
}

func TestWriteFailureClosesLinkOnce(t *testing.T) {
	l, _, released := testLink()
	calls := 0
	l.writeValue = func(context.Context, []byte) error {
		if calls++; calls == 2 {
			return errors.New("not connected")
		}
		return nil
	}
	if n, err := l.Write(make([]byte, 30)); n != 20 || err == nil {
		t.Fatalf("wrote %d: %v", n, err)
	}
	l.Close()
	if *released != 1 {
		t.Fatalf("released %d times", *released)
	}
	select {
	case <-l.stop:
	default:
		t.Fatal("receiver not stopped")
	}
}

// A link whose stream ended must give up its BlueZ connection and
// notification registration without waiting for the caller to close it.
func TestReceiveReleasesLinkWhenStreamEnds(t *testing.T) {
	l, _, released := testLink()
	signals := make(chan *dbus.Signal, 1)
	signals <- changed(l.device, map[string]dbus.Variant{"Connected": dbus.MakeVariant(false)})
	l.receive(signals)
	if *released != 1 {
		t.Fatalf("released %d times", *released)
	}
	l.Close()
	if *released != 1 {
		t.Fatalf("released %d times after Close", *released)
	}
}
