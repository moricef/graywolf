//go:build otabench

package radioota

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/otadelta"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchDeltaChain sends one patch to BALEST (TTGO, table P2) through two
// relays: F4MLV-2 > GENATX (F4MLV-15) > F4MLV-10 > BALEST (F4MLV-16).
// The station must run OTA_BENCH_BASE. Nothing is flashed over USB.
func TestBenchDeltaChain(t *testing.T) {
	dir, version := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_VERSION")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, err := os.ReadFile(os.Getenv("OTA_BENCH_BASE"))
	must(err)
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	must(err)
	const ttgo = 0x54474732
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	priv, err := signing.private()
	must(err)
	raw, err := otadelta.Create(base, image)
	must(err)
	patch, err := otadelta.Pack(raw)
	must(err)
	manifest, err := SignManifest(Manifest{KeyID: signing.KeyID, Board: ttgo, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true,
		BaseSHA256: sha256.Sum256(base), Issued: uint32(time.Now().Unix()), Version: version}, priv)
	must(err)
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.Via != "F4MLV-15" || cfg.RelayRecipient != "GENATX" || len(cfg.Chain) != 0 {
		t.Fatalf("unexpected route: via=%q relay=%q %v", cfg.Via, cfg.RelayRecipient, err)
	}
	secret, err := s.RevealRouteKey(benchTarget)
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	profiles, _ := json.Marshal(struct {
		Normal   Profile `json:"normal"`
		Transfer Profile `json:"transfer"`
	}{cfg.Normal, cfg.Transfer})
	b := &bench{t: t, dir: dir, cfg: cfg, key: credential(t, store, benchTarget, benchSigned), counter: filepath.Join(dir, "counter"), profiles: filepath.Join(dir, "profiles.json")}
	patchPath, routePath := filepath.Join(dir, "patch.bin"), filepath.Join(dir, "route.key")
	must(os.WriteFile(b.profiles, profiles, 0600))
	must(os.WriteFile(patchPath, patch, 0600))
	must(os.WriteFile(routePath, []byte(secret), 0600))
	b.signer = func(rf, _, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	}
	t.Logf("patch %d bytes, image %d, normal %+v, transfer %+v", len(patch), len(image), cfg.Normal, cfg.Transfer)
	b.console = openConsole(t, dir)
	time.Sleep(15 * time.Second) // opening the port may restart the board
	started := time.Now()
	err, _ = b.run("chain", image, manifest, ttgo, []string{"--replace-existing", "--depot-slot", "0", "--delta-patch", patchPath,
		"--expected-version", version, "--via", cfg.Via, "--chain", "F4MLV-10:F4MLV-10", "--route-key-file", routePath,
		"--prepare-route", "--recipient", benchTarget, "--relay-recipient", cfg.RelayRecipient}, nil, func(byte, uint32) error {
		for _, l := range b.console.since(0) {
			if strings.Contains(l, "Unconfirmed application: rollback") {
				return errors.New("the station rolled back")
			}
		}
		return nil
	})
	t.Logf("elapsed %s", time.Since(started).Round(time.Second))
	must(err)
	out, _ := os.ReadFile(filepath.Join(dir, "chain", "engine.out"))
	for _, event := range []string{"delta_stored", "delta_applied", "radio_confirmed", "post_install_verified", "controller_service_restored"} {
		if !strings.Contains(string(out), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
}

// TestBenchSingleRelayRoles puts the bench back on its usual route after
// TestBenchDeltaChain: GENATX is the only relay of BALEST, and F4MLV-10 the
// relay of GENATX. Signed route commands only: no session, no transfer.
func TestBenchSingleRelayRoles(t *testing.T) {
	s := New(benchRoot, nil)
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.Via != "F4MLV-15" || cfg.RelayRecipient != "GENATX" {
		t.Fatalf("unexpected route: via=%q relay=%q %v", cfg.Via, cfg.RelayRecipient, err)
	}
	store, err := configstore.Open(benchDB)
	if err != nil {
		t.Fatal(err)
	}
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	emit := func(event string, fields map[string]any) {
		if strings.HasPrefix(event, "preparation_") && event != "preparation_heard" || strings.HasPrefix(event, "route_") {
			t.Log(event, fields["recipient"], fields["command"], fields["text"])
		}
	}
	br, err := openBridge(cfg.Bridge, openOTAPort, wallClock{}, emit)
	if err != nil {
		t.Fatal(err)
	}
	e := &nativeEngine{bridge: br, clock: wallClock{}, source: benchSource, target: benchSigned, relay: cfg.Via,
		normal: cfg.Normal, transfer: cfg.Transfer, event: emit, depotSlot: -1,
		preparation: preparationConfig{Recipient: benchTarget, RelayRecipient: cfg.RelayRecipient,
			Signer: func(rf, _, controller, command string) (string, uint64, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return commands.ReserveEnvelope(ctx, rf, controller, command)
			}}}
	defer func() {
		if err := e.close(); err != nil {
			t.Error(err)
		}
	}()
	if err = e.configureProfiles(); err == nil {
		err = e.ensureRole("F4MLV-10", "F4MLV-10", "OTA=RELAY,"+cfg.Via, "OTA ROUTE RELAY "+benchSource+">"+cfg.Via+" KEY=1", nil)
	}
	if err == nil {
		err = e.prepareRoute()
	}
	if err != nil {
		t.Fatal(err)
	}
}
