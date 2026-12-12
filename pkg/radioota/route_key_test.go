package radioota

import (
	"strings"
	"testing"
)

func TestNetworkRouteKeyIsOfferedAndRevealed(t *testing.T) {
	s := New(t.TempDir(), nil)
	first := strings.Repeat("A", 43)
	cfg := settings()
	cfg.Via, cfg.RouteSecret = "RELAY", first
	if err := s.Save("GENATX", cfg); err != nil {
		t.Fatal(err)
	}
	// A new relayed route without its own key gets the network key.
	other := settings()
	other.Via = "RELAY"
	if err := s.Save("BALEST", other); err != nil {
		t.Fatal(err)
	}
	got, err := s.Settings("BALEST")
	if err != nil || !got.HasRouteSecret || got.RouteKeyFingerprint != keyFingerprint(first) || got.NetworkKeyFingerprint != keyFingerprint(first) || got.RouteSecret != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if key, err := s.RevealRouteKey("BALEST"); err != nil || key != first {
		t.Fatal("reveal", err)
	}
	// A route with its own key keeps it; the network key stays the first one.
	second := strings.Repeat("B", 43)
	third := settings()
	third.Via, third.RouteSecret = "RELAY", second
	if err := s.Save("MINGMT", third); err != nil {
		t.Fatal(err)
	}
	if key, _ := s.RevealRouteKey("MINGMT"); key != second {
		t.Fatal("own key not kept")
	}
	if got, _ := s.Settings("MINGMT"); got.NetworkKeyFingerprint != keyFingerprint(first) {
		t.Fatal("network key replaced")
	}
	// Direct routes get no route key, and nothing is revealed for an unknown station without network key.
	empty := New(t.TempDir(), nil)
	if _, err := empty.RevealRouteKey("NOBODY"); err == nil {
		t.Fatal("reveal without any key")
	}
}
