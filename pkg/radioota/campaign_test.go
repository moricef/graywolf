package radioota

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type campaignBench struct {
	*Service
	image    []byte
	launched chan string
	finish   chan string // state each update ends with
}

func newCampaignBench(t *testing.T, targets ...string) *campaignBench {
	t.Helper()
	settle, poll := campaignSettle, campaignPoll
	campaignSettle, campaignPoll = 0, time.Millisecond
	b := &campaignBench{Service: New(t.TempDir(), nil), image: preparedFake(0x54474732, "").image, launched: make(chan string, 9), finish: make(chan string)}
	t.Cleanup(func() {
		b.waitLoop(t)
		campaignSettle, campaignPoll = settle, poll
	})
	p := Profile{Frequency: 433775000, Bandwidth: 125000, SF: 12, CR: 5, Power: 2}
	for _, target := range targets {
		if err := b.Save(target, Settings{TargetBoard: "ttgo-lora32-v21", Bridge: "SIMULATED-NO-RADIO", Normal: p, Transfer: p, Campaigns: true}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	b.SetLauncher(func(target string, image []byte, _ Options) (*Job, error) {
		if !bytes.Equal(image, b.image) {
			return nil, errors.New("wrong image")
		}
		b.mu.Lock()
		if b.active != "" {
			b.mu.Unlock()
			return nil, ErrBusy
		}
		n++
		j := &Job{ID: fmt.Sprint("job", n), Target: target, State: "running"}
		b.jobs[target], b.active = j, j.ID
		copy := *j
		b.mu.Unlock()
		b.launched <- target
		go func() {
			state := <-b.finish
			b.mu.Lock()
			defer b.mu.Unlock()
			j.State, b.active = state, ""
		}()
		return &copy, nil
	})
	return b
}

func (b *campaignBench) waitLoop(t *testing.T) *Campaign {
	t.Helper()
	for i := 0; i < 5000; i++ {
		b.mu.Lock()
		running := b.campaignLoop
		b.mu.Unlock()
		if !running {
			return b.Campaign()
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("campaign runner did not return")
	return nil
}

func (b *campaignBench) add(t *testing.T, target string) {
	t.Helper()
	if _, err := b.AddCampaignStep(target, b.image, Options{ExpectedVersion: "new", PrepareRoute: true}); err != nil {
		t.Fatal(err)
	}
}

func TestCampaignUpdatesOneStationAtATimeAndStopsAtTheFirstFailure(t *testing.T) {
	b := newCampaignBench(t, "ONE", "TWO", "THREE")
	for _, target := range []string{"ONE", "TWO", "THREE"} {
		b.add(t, target)
	}
	if _, err := b.StartCampaign("", "", false, false); err != nil {
		t.Fatal(err)
	}
	if got := <-b.launched; got != "ONE" {
		t.Fatal(got)
	}
	time.Sleep(20 * time.Millisecond)
	if len(b.launched) != 0 {
		t.Fatal("a second station left the channel during the first update")
	}
	if _, err := b.AddCampaignStep("ONE", b.image, Options{ExpectedVersion: "x"}); !errors.Is(err, ErrCampaignRunning) {
		t.Fatal(err)
	}
	if err := b.RemoveCampaign(); !errors.Is(err, ErrCampaignRunning) {
		t.Fatal(err)
	}
	b.finish <- "succeeded"
	if got := <-b.launched; got != "TWO" {
		t.Fatal(got)
	}
	b.finish <- "failed"
	c := b.waitLoop(t)
	if c.State != CampaignStopped || !strings.HasPrefix(c.Error, "TWO: ") || c.Steps[0].State != StepSucceeded || c.Steps[1].State != StepFailed || c.Steps[2].State != StepPending || len(b.launched) != 0 {
		t.Fatalf("%+v", c)
	}
	// Resuming tries the failed station again, never the updated one.
	if _, err := b.StartCampaign("", "", false, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TWO", "THREE"} {
		if got := <-b.launched; got != want {
			t.Fatal(got, want)
		}
		b.finish <- "succeeded"
	}
	if c = b.waitLoop(t); c.State != CampaignDone || c.Error != "" {
		t.Fatalf("%+v", c)
	}
	if err := b.RemoveCampaign(); err != nil || b.Campaign() != nil {
		t.Fatal(err)
	}
}

func TestCampaignPauseLetsTheRunningUpdateFinish(t *testing.T) {
	b := newCampaignBench(t, "ONE", "TWO")
	b.add(t, "ONE")
	b.add(t, "TWO")
	if _, err := b.StartCampaign("", "", false, false); err != nil {
		t.Fatal(err)
	}
	<-b.launched
	if _, err := b.PauseCampaign(false); err != nil {
		t.Fatal(err)
	}
	b.finish <- "succeeded"
	c := b.waitLoop(t)
	if c.State != CampaignPaused || c.Steps[0].State != StepSucceeded || c.Steps[1].State != StepPending || len(b.launched) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestCampaignNeedsConsentAndNeverResumesByItself(t *testing.T) {
	b := newCampaignBench(t, "ONE")
	b.add(t, "ONE")
	cfg, _ := b.Settings("ONE")
	cfg.Campaigns = false
	if err := b.Save("ONE", cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddCampaignStep("ONE", b.image, Options{ExpectedVersion: "other"}); err == nil || !strings.Contains(err.Error(), "allow campaigns") {
		t.Fatal(err)
	}
	// Consent withdrawn after the step was added.
	if _, err := b.StartCampaign("", "", false, false); err != nil {
		t.Fatal(err)
	}
	if c := b.waitLoop(t); c.State != CampaignStopped || len(b.launched) != 0 {
		t.Fatalf("%+v", c)
	}
	b.mu.Lock()
	b.campaign.State, b.campaign.Steps[0].State = CampaignRunning, StepRunning
	err := b.saveCampaign()
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if c := New(b.root, nil).Campaign(); c.State != CampaignStopped || c.Steps[0].State != StepFailed {
		t.Fatalf("%+v", c)
	}
	b.mu.Lock()
	b.campaign.State = CampaignStopped
	b.mu.Unlock()
}

func TestCampaignHours(t *testing.T) {
	at := func(v string) time.Time { x, _ := time.Parse("15:04", v); return x }
	for _, c := range []struct {
		from, to, now string
		want          bool
	}{{"", "", "12:00", true}, {"09:00", "17:00", "09:00", true}, {"09:00", "17:00", "17:00", false},
		{"22:00", "06:00", "23:30", true}, {"22:00", "06:00", "05:59", true}, {"22:00", "06:00", "12:00", false}} {
		if inHours(c.from, c.to, at(c.now)) != c.want {
			t.Error(c)
		}
	}
	b := newCampaignBench(t, "ONE")
	b.add(t, "ONE")
	for _, h := range [][2]string{{"9:00", "17:00"}, {"09:00", ""}, {"09:00", "09:00"}, {"25:00", "26:00"}} {
		if _, err := b.StartCampaign(h[0], h[1], false, false); err == nil {
			t.Error("accepted", h)
		}
	}
}

func TestCampaignSendsOnceThenUpdatesEachStation(t *testing.T) {
	b := newCampaignBench(t, "ONE", "TWO", "THREE")
	air, _, _ := newGroupAir(t, 0.05, "SIGN-1", "SIGN-2", "SIGN-3")
	signed := map[string]string{"ONE": "SIGN-1", "TWO": "SIGN-2", "THREE": "SIGN-3"}
	for _, s := range air.stations {
		s.image = b.image
		s.lastCounter = 0
	}
	b.openPort, b.engineClock = func(string) (otaPort, error) { return air, nil }, air.clock
	b.SetStationKeyResolver(func(rf string) (string, string, error) {
		return signed[rf], base64.RawURLEncoding.EncodeToString(air.stations[signed[rf]].key), nil
	})
	groups := 0
	b.SetGroupLauncher(func(targets []string, start func(string) error) error {
		groups++
		if len(targets) != 2 {
			t.Error(targets)
		}
		return start(air.source)
	})
	if _, err := b.AddCampaignStep("ONE", b.image, Options{ExpectedVersion: "new", ReplaceExisting: true}); err != nil {
		t.Fatal(err)
	}
	b.add(t, "TWO")
	// Another version is another transfer.
	if _, err := b.AddCampaignStep("THREE", b.image, Options{ExpectedVersion: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartCampaign("", "", true, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ONE", "TWO", "THREE"} {
		if got := <-b.launched; got != want {
			t.Fatal(got, want)
		}
		if want == "ONE" {
			g := b.Campaign().Group
			if g == nil || g.State != "done" || len(g.Members) != 2 || g.Members[0].Written != len(b.image) || g.Members[1].Written != len(b.image) {
				t.Fatalf("%+v", g)
			}
			if b.Campaign().Steps[0].Options.ReplaceExisting {
				t.Fatal("the update would erase the image just received")
			}
			if !air.complete("SIGN-1") || !air.complete("SIGN-2") || air.complete("SIGN-3") || !air.bridgeOff || !air.closed {
				t.Fatal("the image was not received by the group")
			}
		}
		b.finish <- "succeeded"
	}
	if c := b.waitLoop(t); c.State != CampaignDone || groups != 1 {
		t.Fatalf("%d %+v", groups, c)
	}
}

func TestCampaignFallsBackToIndividualUpdates(t *testing.T) {
	b := newCampaignBench(t, "ONE", "TWO")
	b.add(t, "ONE")
	b.add(t, "TWO")
	b.SetGroupLauncher(func([]string, func(string) error) error { return errors.New("port unavailable") })
	if _, err := b.StartCampaign("", "", true, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		<-b.launched
		b.finish <- "succeeded"
	}
	if c := b.waitLoop(t); c.State != CampaignDone || c.Group.Error != "port unavailable" {
		t.Fatalf("%+v", c)
	}
}
