package radioota

import (
	"bytes"
	"strings"
	"testing"
)

func TestDepotStoresWithoutInstalling(t *testing.T) {
	p := newFakeOTA(0x51524c50) // QRP Labs station
	p.image = bytes.Repeat([]byte{0x6b}, 9000)
	p.image[0] = 0xe9
	args := append(nativeArgs(t, p), "--depot-slot", "1")
	// A Heltec image kept for a neighbour.
	for i, a := range args {
		if a == "--board-id" {
			args[i+1] = "0x484C5633"
		}
	}
	var out bytes.Buffer
	if err := runNative(args, &out, func(string) (otaPort, error) { return p, nil }, p.clock); err != nil {
		t.Fatal(err, out.String())
	}
	if p.depot != 2 || p.depotBoard != 0x484c5633 || !bytes.Equal(p.received, p.image) {
		t.Fatal("image not received into depot slot 2 for its own board", p.depot, p.depotBoard)
	}
	if p.pending || p.running != 0x10000 || strings.Contains(out.String(), "activation_starting") {
		t.Fatal("a depot image must never be activated")
	}
	if !strings.Contains(out.String(), "depot_stored") {
		t.Fatal(out.String())
	}
}

func TestDepotRefusedByAStationWithoutDepot(t *testing.T) {
	p := newFakeOTA(0x54474732)
	p.image = bytes.Repeat([]byte{0x6b}, 9000)
	p.image[0] = 0xe9
	p.fault = "no-depot"
	err := runNative(append(nativeArgs(t, p), "--depot-slot", "0"), &bytes.Buffer{}, func(string) (otaPort, error) { return p, nil }, p.clock)
	if err == nil || !strings.Contains(err.Error(), "no image depot") || p.manifestCount != 0 {
		t.Fatal(err)
	}
}

func TestDepotNeedsAnEightMegabyteStation(t *testing.T) {
	s := New(t.TempDir(), nil)
	cfg := settings()
	cfg.TargetBoard = "ttgo-lora32-v21"
	if err := s.Save("GENATX", cfg); err != nil {
		t.Fatal(err)
	}
	_, err := s.Start("GENATX", "F4MLV-2", "F4MLV-15", strings.Repeat("A", 43), bytes.Repeat([]byte{0xe9}, 4096), Options{ExpectedVersion: "x", DepotSlot: 1})
	if err == nil || !strings.Contains(err.Error(), "8 MB") {
		t.Fatal(err)
	}
}
