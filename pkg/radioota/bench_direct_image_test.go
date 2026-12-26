//go:build otabench

package radioota

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchDirectImage sends a complete signed TTGO image to F4MLV-10 over a
// direct link. That board keeps the original partition table: no patch.
func TestBenchDirectImage(t *testing.T) {
	const station, ttgo = "F4MLV-10", 0x54474732
	dir, version := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_VERSION")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	must(err)
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	priv, err := signing.private()
	must(err)
	manifest, err := SignManifest(Manifest{KeyID: signing.KeyID, Board: ttgo, Size: uint32(len(image)), SHA256: sha256.Sum256(image),
		Issued: uint32(time.Now().Unix()), Version: version}, priv)
	must(err)
	cfg, err := s.Settings(benchTarget)
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	profiles, err := json.Marshal(map[string]Profile{"normal": cfg.Normal, "transfer": cfg.Transfer})
	must(err)
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		must(os.WriteFile(p, data, 0600))
		return p
	}
	args := []string{"--bridge", cfg.Bridge, "--source", benchSource, "--target", station,
		"--key-file", write("target.key", []byte(base64.RawURLEncoding.EncodeToString(credential(t, store, station, station)))),
		"--counter-file", filepath.Join(dir, "counter"), "--image", write("image.bin", image), "--log", filepath.Join(dir, "transfer.jsonl"),
		"--pause-file", filepath.Join(dir, "pause.request"), "--windowed", "--block-size", "128", "--negotiate-profile",
		"--radio-profiles", write("profiles.json", profiles), "--board-id", "0x54474732", "--expected-version", version,
		"--prepare-route", "--recipient", station}
	if os.Getenv("OTA_BENCH_UNSIGNED") == "" {
		args = append(args, "--manifest", write("manifest.bin", manifest))
	}
	out, err := os.Create(filepath.Join(dir, "engine.out"))
	must(err)
	defer out.Close()
	started := time.Now()
	err = runNative(args, out, openOTAPort, wallClock{}, preparationConfig{Signer: func(rf, _, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	}})
	t.Logf("elapsed %s", time.Since(started).Round(time.Second))
	must(err)
	log, err := os.ReadFile(filepath.Join(dir, "transfer.jsonl"))
	must(err)
	for _, event := range []string{"radio_confirmed", "post_install_verified", "controller_service_restored"} {
		if !strings.Contains(string(log), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
}
