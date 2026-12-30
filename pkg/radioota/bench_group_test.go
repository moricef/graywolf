//go:build otabench

package radioota

import (
	"context"
	"encoding/base64"
	"os"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchGroupCampaign sends one TTGO image once to BALEST, which installs
// it, and to the image depot of GENATX, which keeps it. OTA_BENCH_ROOT is a
// copy of the Graywolf OTA folder: the saved station settings are not touched.
func TestBenchGroupCampaign(t *testing.T) {
	root := os.Getenv("OTA_BENCH_ROOT")
	if root == "" || root == benchRoot {
		t.Fatal("OTA_BENCH_ROOT must be a copy")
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
	s.SetLauncher(func(target string, image []byte, opts Options) (*Job, error) {
		signed, secret, err := resolve(target)
		if err != nil {
			return nil, err
		}
		if raw, err := base64.RawURLEncoding.DecodeString(secret); err != nil || len(raw) != 32 {
			t.Error("bad key for", target)
		}
		return s.Start(target, benchSource, signed, secret, image, opts)
	})
	s.SetGroupLauncher(func(_ []string, start func(string) error) error { return start(benchSource) })
	version := os.Getenv("OTA_BENCH_VERSION")
	for target, opts := range map[string]Options{
		"BALEST": {ExpectedVersion: version, PrepareRoute: true, ReplaceExisting: true},
		"GENATX": {ExpectedVersion: version, PrepareRoute: true, ReplaceExisting: true, DepotSlot: 2, ImageBoard: "ttgo-lora32-v21"},
	} {
		cfg, err := s.Settings(target)
		must(err)
		cfg.Via, cfg.RelayRecipient, cfg.Chain, cfg.TargetNormal, cfg.Campaigns = "", "", nil, nil, true
		must(s.Save(target, cfg))
		_, err = s.AddCampaignStep(target, image, opts)
		must(err)
	}
	started := time.Now()
	_, err = s.StartCampaign("", "", true, false)
	must(err)
	for time.Since(started) < 75*time.Minute {
		time.Sleep(time.Second)
		s.mu.Lock()
		running := s.campaignLoop
		s.mu.Unlock()
		if !running {
			break
		}
	}
	c := s.Campaign()
	t.Logf("elapsed %s, group %+v", time.Since(started).Round(time.Second), c.Group)
	for _, step := range c.Steps {
		t.Logf("%s: %s %s, %s", step.Target, step.State, step.Error, step.Finished.Sub(*step.Started).Round(time.Second))
	}
	if c.State != CampaignDone || c.Group == nil || c.Group.State != "done" {
		t.Fatal(c.State, c.Error)
	}
	for _, m := range c.Group.Members {
		if m.Written != len(image) {
			t.Error(m)
		}
	}
}
