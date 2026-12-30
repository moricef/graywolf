//go:build otabench

package radioota

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchCascade runs campaigns one after the other, as the campaign panel
// does. OTA_BENCH_ROOT is a copy of the Graywolf OTA folder and OTA_BENCH_PLAN
// a JSON file: [{"cascade":true,"steps":[{"target":…,"image":…,"options":{…},
// "via":…,"relay_recipient":…,"chain":[…]}]}].
func TestBenchCascade(t *testing.T) {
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
	var plan []struct {
		Cascade bool `json:"cascade"`
		Steps   []struct {
			Target         string  `json:"target"`
			Image          string  `json:"image"`
			Options        Options `json:"options"`
			Via            string  `json:"via"`
			RelayRecipient string  `json:"relay_recipient"`
			Chain          []Hop   `json:"chain"`
			Power          int     `json:"transfer_power"`
		} `json:"steps"`
	}
	raw, err := os.ReadFile(os.Getenv("OTA_BENCH_PLAN"))
	must(err)
	must(json.Unmarshal(raw, &plan))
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
		job, err := s.Start(target, benchSource, signed, secret, image, opts)
		if err != nil {
			t.Logf("%s not started (served by %q): %v", target, opts.ServeFrom, err)
		} else {
			t.Logf("%s started, served by %q, job %s", target, opts.ServeFrom, job.ID)
		}
		return job, err
	})
	for n, campaign := range plan {
		for _, x := range campaign.Steps {
			image, err := os.ReadFile(x.Image)
			must(err)
			cfg, err := s.Settings(x.Target)
			must(err)
			cfg.Via, cfg.RelayRecipient, cfg.Chain, cfg.TargetNormal, cfg.Campaigns = x.Via, x.RelayRecipient, x.Chain, nil, true
			if x.Power != 0 {
				cfg.Transfer.Power = x.Power
			}
			must(s.Save(x.Target, cfg))
			_, err = s.AddCampaignStep(x.Target, image, x.Options)
			must(err)
		}
		_, err = s.StartCampaign("", "", false, campaign.Cascade)
		must(err)
		for running := true; running; {
			time.Sleep(time.Second)
			s.mu.Lock()
			running = s.campaignLoop
			s.mu.Unlock()
		}
		c := s.Campaign()
		for _, step := range c.Steps {
			if step.Started != nil && step.Finished != nil {
				t.Logf("campaign %d, %s: %s %s, served by %q, %s", n+1, step.Target, step.State, step.Error, step.ServedBy, step.Finished.Sub(*step.Started).Round(time.Second))
			}
		}
		if c.State != CampaignDone {
			t.Fatal(c.State, c.Error)
		}
	}
}
