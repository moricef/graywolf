package radioota

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// FAR is behind MID, itself behind NEAR. Each one gets its image from the
// station updated just before it; ALONE is heard by the controller.
func TestCascadeServesEachStationFromTheOneBeforeIt(t *testing.T) {
	b := newCampaignBench(t, "FAR", "MID", "NEAR", "ALONE")
	route := func(target, via string, chain ...Hop) {
		cfg, err := b.Settings(target)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Via, cfg.RelayRecipient, cfg.RouteSecret, cfg.Chain = via, via, secret, chain
		if err = b.Save(target, cfg); err != nil {
			t.Fatal(err)
		}
	}
	route("MID", "NEAR")
	route("FAR", "NEAR", Hop{Callsign: "F4MLV-12", Recipient: "MID"})
	var asked []string
	refuse := ""
	inner := b.launcher
	b.SetLauncher(func(target string, image []byte, opts Options) (*Job, error) {
		asked = append(asked, target+"<"+opts.ServeFrom)
		if refuse != "" && opts.ServeFrom == refuse {
			return nil, errors.New("no control key")
		}
		return inner(target, image, opts)
	})
	run := func(cascade bool, states ...string) *Campaign {
		asked = nil
		if _, err := b.StartCampaign("", "", false, cascade); err != nil {
			t.Fatal(err)
		}
		for _, state := range states {
			<-b.launched
			b.finish <- state
		}
		return b.waitLoop(t)
	}
	add := func() {
		for _, target := range []string{"FAR", "MID", "NEAR", "ALONE"} {
			b.add(t, target)
		}
	}
	add()
	c := run(true, "succeeded", "succeeded", "succeeded", "succeeded")
	if want := []string{"NEAR<", "ALONE<", "MID<NEAR", "FAR<MID"}; !slices.Equal(asked, want) || c.State != CampaignDone {
		t.Fatal(asked, c.State)
	}
	if c.Steps[3].Target != "FAR" || c.Steps[3].ServedBy != "MID" || c.Steps[3].Options.ServeFrom != "" {
		t.Fatalf("%+v", c.Steps[3])
	}
	// A failed relay stops the campaign before the stations behind it, and the
	// next start resumes there.
	add()
	c = run(true, "succeeded", "succeeded", "failed")
	if c.State != CampaignStopped || !strings.HasPrefix(c.Error, "MID: ") || len(asked) != 3 {
		t.Fatal(c.State, c.Error, asked)
	}
	// A relay that cannot serve leaves its target to the controller.
	refuse = "NEAR"
	c = run(true, "succeeded", "succeeded")
	if want := []string{"MID<NEAR", "MID<", "FAR<MID"}; !slices.Equal(asked, want) || c.State != CampaignDone || c.Steps[2].ServedBy != "" {
		t.Fatal(asked, c.State)
	}
	// Without the option, the order and the sender are those of the operator.
	add()
	run(false, "succeeded", "succeeded", "succeeded", "succeeded")
	if want := []string{"FAR<", "MID<", "NEAR<", "ALONE<"}; !slices.Equal(asked, want) {
		t.Fatal(asked)
	}
}
