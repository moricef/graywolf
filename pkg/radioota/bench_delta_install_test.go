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

// TestBenchDeltaInstall sends one signed patch over the route saved in
// Graywolf, without any provoked fault: GENATX directly, BALEST through GENATX.
// OTA_BENCH_STATION names the station, which must run OTA_BENCH_BASE.
func TestBenchDeltaInstall(t *testing.T) {
	dir, version, station := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_VERSION"), os.Getenv("OTA_BENCH_STATION")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	known := map[string]struct {
		signed, console, via string
		board                uint32
	}{
		"GENATX": {"F4MLV-15", genatxConsole, "", 0x484c5633},
		"BALEST": {"F4MLV-16", benchConsole, "F4MLV-15", 0x54474732},
	}
	target, ok := known[station]
	if !ok {
		t.Skip("OTA_BENCH_STATION is not set")
	}
	base, err := os.ReadFile(os.Getenv("OTA_BENCH_BASE"))
	must(err)
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	must(err)
	raw, err := otadelta.Create(base, image)
	must(err)
	patch, err := otadelta.Pack(raw)
	must(err)
	t.Logf("%s: patch %d bytes, image %d", station, len(patch), len(image))
	if dir == "" {
		return // size only
	}
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	priv, err := signing.private()
	must(err)
	manifest, err := SignManifest(Manifest{KeyID: signing.KeyID, Board: target.board, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true,
		BaseSHA256: sha256.Sum256(base), Issued: uint32(time.Now().Unix()), Version: version}, priv)
	must(err)
	cfg, err := s.Settings(station)
	if err != nil || cfg.Via != target.via || len(cfg.Chain) != 0 {
		t.Fatalf("unexpected route: via=%q relay=%q %v", cfg.Via, cfg.RelayRecipient, err)
	}
	store, err := configstore.Open(benchDB)
	must(err)
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	b := &bench{t: t, dir: dir, cfg: cfg, counter: filepath.Join(dir, "counter"), profiles: filepath.Join(dir, "profiles.json")}
	patchPath := filepath.Join(dir, "patch.bin")
	must(os.WriteFile(b.profiles, profiles, 0600))
	must(os.WriteFile(patchPath, patch, 0600))
	args := []string{"--replace-existing", "--depot-slot", "0", "--delta-patch", patchPath, "--expected-version", version}
	if cfg.Via != "" {
		secret, err := s.RevealRouteKey(station)
		must(err)
		routePath := filepath.Join(dir, "route.key")
		must(os.WriteFile(routePath, []byte(secret), 0600))
		commands := remoteactions.NewCommandCredentialStore(store.DB())
		b.signer = func(rf, _, controller, command string) (string, uint64, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return commands.ReserveEnvelope(ctx, rf, controller, command)
		}
		args = append(args, "--via", cfg.Via, "--route-key-file", routePath, "--prepare-route",
			"--recipient", station, "--relay-recipient", cfg.RelayRecipient)
	}
	con := openConsoleAt(t, dir, target.console, "console.log")
	time.Sleep(25 * time.Second) // opening the port may restart the board
	started := time.Now()
	err, _ = b.runTo(target.signed, credential(t, store, station, target.signed), con, "install", image, manifest, target.board, args, nil, func(byte, uint32) error {
		for _, l := range con.since(0) {
			if strings.Contains(l, "Unconfirmed application: rollback") {
				return errors.New("the station rolled back")
			}
		}
		return nil
	})
	t.Logf("elapsed %s", time.Since(started).Round(time.Second))
	must(err)
	out, _ := os.ReadFile(filepath.Join(dir, "install", "engine.out"))
	for _, event := range []string{"delta_stored", "delta_applied", "radio_confirmed", "post_install_verified"} {
		if !strings.Contains(string(out), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
}
