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

func depotPreflight(t *testing.T, board uint32, fault string) string {
	t.Helper()
	p := preparedFake(board, "F4MLV-10")
	p.fakeOTA.fault = fault
	p.committed = 4096
	args := append(nativeArgs(t, p.fakeOTA), "--prepare-route", "--recipient", p.rfTarget, "--relay-recipient", p.rfRelay, "--preflight-only")
	var log bytes.Buffer
	if err := runNative(args, &log, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign}); err != nil {
		t.Fatal(err, log.String())
	}
	if p.committed != 4096 || p.manifestCount != 0 {
		t.Fatal("preflight changed candidate")
	}
	return log.String()
}

func TestPreflightReportsTheImageDepot(t *testing.T) {
	out := depotPreflight(t, 0x484c5633, "")
	want := `"slots":[{"complete":false},{"complete":true,"size":1806144,"board":"TTGO LoRa32 V2.1","sha256":"` + strings.Repeat("87", 32) + `"}]`
	if !strings.Contains(out, `"event":"depot_status"`) || !strings.Contains(out, want) {
		t.Fatal(out)
	}
}

// Firmware older than the depot refuses DEPOT_STATUS; the check still passes.
func TestPreflightWithoutDepotFirmwareStillSucceeds(t *testing.T) {
	out := depotPreflight(t, 0x54474732, "no-depot")
	if strings.Contains(out, `"event":"depot_status"`) || !strings.Contains(out, "preflight_verified") {
		t.Fatal(out)
	}
}
