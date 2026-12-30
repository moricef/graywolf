//go:build otabench

package radioota

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchPreflight checks the saved route to OTA_BENCH_TARGET, without
// sending an image. OTA_BENCH_ROOT is a copy of the Graywolf OTA folder.
func TestBenchPreflight(t *testing.T) {
	root, target := os.Getenv("OTA_BENCH_ROOT"), os.Getenv("OTA_BENCH_TARGET")
	if root == "" || root == benchRoot || target == "" {
		t.Fatal("OTA_BENCH_ROOT must be a copy, OTA_BENCH_TARGET a station")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	s := New(root, nil)
	resolve := func(rf string) (string, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		row, err := commands.GetByTarget(ctx, rf)
		if err != nil {
			return "", "", err
		}
		return row.SignedTarget, row.SecretBase64URL, nil
	}
	s.SetStationKeyResolver(resolve)
	s.SetCommandSigner(func(rf, _, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	})
	signed, secret, err := resolve(target)
	must(err)
	_, err = s.Start(target, benchSource, signed, secret, image, Options{PrepareRoute: true, PreflightOnly: true, ExpectedVersion: "check"})
	must(err)
	for {
		time.Sleep(time.Second)
		if j := s.Status(target); j.State != "running" {
			t.Logf("%s: %s %s", target, j.State, j.Error)
			return
		}
	}
}
