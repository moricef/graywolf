package radioota

import (
	"errors"
	"slices"
)

var errNotServed = errors.New("no station serves this update")

// lastRelay names the relay that hears the target: its signed callsign and
// the name it uses on the air. Both are empty without a relay.
func (s Settings) lastRelay() (callsign, recipient string) {
	callsign, recipient = s.Via, s.RelayRecipient
	if n := len(s.Chain); n > 0 {
		callsign, recipient = s.Chain[n-1].Callsign, s.Chain[n-1].Recipient
	}
	if recipient == "" {
		recipient = callsign
	}
	return callsign, recipient
}

// orderCascade puts the updates still to do in the order of their distance, so
// that a relay is updated before the stations behind it. With s.mu held.
func (s *Service) orderCascade(c *Campaign) {
	distance := func(step CampaignStep) int {
		cfg, err := s.load(step.Target)
		switch {
		case step.State != StepPending:
			return -1
		case err != nil || cfg.Via == "":
			return 0
		}
		return 1 + len(cfg.Chain)
	}
	slices.SortStableFunc(c.Steps, func(a, b CampaignStep) int { return distance(a) - distance(b) })
}

// cascadeServer returns the relay next to the target of a step when it holds
// the image of that step, running or stored in its depot; "" otherwise. That
// image is the one Graywolf installed or stored there. With s.mu held.
func (s *Service) cascadeServer(c *Campaign, step CampaignStep) string {
	cfg, err := s.load(step.Target)
	if err != nil || step.Options.ServeFrom != "" || step.Options.DeltaBase != "" ||
		cfg.TargetNormal != nil && *cfg.TargetNormal != cfg.Normal {
		return ""
	}
	_, relay := cfg.lastRelay()
	if relay == "" {
		return ""
	}
	for _, x := range c.Steps {
		if x.Target == relay && x.State == StepSucceeded && x.SHA256 == step.SHA256 {
			return relay
		}
	}
	if j := s.jobs[relay]; j != nil && j.State == "succeeded" && j.Final != nil && j.Final.ImageSHA == step.SHA256 {
		return relay
	}
	return ""
}
