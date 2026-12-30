//go:build otabench

package radioota

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchRouteOff takes the T-Beam out of an earlier route: a preparation
// check of a station in direct range clears the relay role it still holds.
func TestBenchRouteOff(t *testing.T) {
	root := os.Getenv("OTA_BENCH_ROOT")
	if root == "" || root == benchRoot {
		t.Fatal("OTA_BENCH_ROOT must be a copy")
	}
	const station = "F4MLV-17"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s := New(root, nil)
	cfg, err := s.Settings("GENATX") // same controller and radio profiles
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	cred, err := commands.GetByTarget(context.Background(), station)
	must(err)
	secret, err := base64.RawURLEncoding.DecodeString(cred.SecretBase64URL)
	must(err)
	dir := filepath.Join(root, "route-off")
	must(os.MkdirAll(dir, 0700))
	profiles, _ := json.Marshal(struct {
		Normal   Profile `json:"normal"`
		Transfer Profile `json:"transfer"`
	}{cfg.Normal, cfg.Transfer})
	b := &bench{t: t, dir: dir, cfg: cfg, counter: filepath.Join(root, "counters", key(benchSource+"\x00"+cred.SignedTarget)+".counter"),
		profiles: filepath.Join(dir, "profiles.json")}
	must(os.WriteFile(b.profiles, profiles, 0600))
	b.signer = func(rf, _, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	}
	const board = 0x54423157 // T-Beam 1W
	err, _ = b.runTo(cred.SignedTarget, secret, &console{}, station, b.image(1, 1), nil, board,
		[]string{"--prepare-route", "--recipient", station, "--preflight-only"}, nil, nil)
	must(err)
}
