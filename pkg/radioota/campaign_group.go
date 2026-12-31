package radioota

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CampaignGroup is the shared transfer that precedes the individual updates.
type CampaignGroup struct {
	SHA256  string                `json:"sha256"`
	State   string                `json:"state"` // running, done or failed
	Total   int                   `json:"total"`
	Error   string                `json:"error,omitempty"`
	Members []CampaignGroupMember `json:"members"`
}
type CampaignGroupMember struct {
	Target  string `json:"target"`
	Written int    `json:"written"`
	Error   string `json:"error,omitempty"`
}

// GroupLauncher checks the controller port, then calls StartGroup.
type GroupLauncher func(targets []string, start func(source string) error) error

func (s *Service) SetGroupLauncher(l GroupLauncher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groupLauncher = l
}

// groupSteps returns the pending steps that can share the transfer of the
// image of the first one. It is called with s.mu held.
func (s *Service) groupSteps(c *Campaign, first int) (out []CampaignStep) {
	if !c.Broadcast || s.groupLauncher == nil || s.groupTried[c.Steps[first].SHA256] {
		return nil
	}
	head := c.Steps[first]
	lead, err := s.load(head.Target)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, step := range c.Steps[first:] {
		cfg, err := s.load(step.Target)
		if err != nil || step.State != StepPending || seen[step.Target] || !cfg.Campaigns || groupRefusal(step, cfg) != nil ||
			step.SHA256 != head.SHA256 || step.ExpectedVersion != head.ExpectedVersion || step.Options.Unsigned != head.Options.Unsigned ||
			cfg.Bridge != lead.Bridge || cfg.Normal != lead.Normal || cfg.Transfer != lead.Transfer {
			continue
		}
		seen[step.Target] = true
		if out = append(out, step); len(out) == maxGroup {
			break
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// runCampaignGroup sends the image once. Its failure is not that of the
// campaign: each station is then updated, or completed, by its own step.
func (s *Service) runCampaignGroup(steps []CampaignStep, launch GroupLauncher) error {
	image, err := os.ReadFile(s.campaignImage(steps[0].SHA256))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(image)
	if hex.EncodeToString(sum[:]) != steps[0].SHA256 {
		return errors.New("the kept firmware file changed: add it again")
	}
	var targets []string
	group := &CampaignGroup{SHA256: steps[0].SHA256, State: "running", Total: len(image)}
	for _, step := range steps {
		targets = append(targets, step.Target)
		group.Members = append(group.Members, CampaignGroupMember{Target: step.Target})
	}
	var run func() error
	err = launch(targets, func(source string) (err error) {
		run, err = s.prepareGroup(source, steps, image, group)
		return err
	})
	if err == nil {
		err = run()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != nil {
		s.active, s.groupNames, s.groupDir = "", nil, ""
	}
	if errors.Is(err, ErrBusy) {
		return err
	}
	s.groupTried[steps[0].SHA256] = true
	group.State = "done"
	if err != nil {
		group.State, group.Error = "failed", err.Error()
	}
	s.campaign.Group = group
	return s.saveCampaign()
}

// prepareGroup reserves the radio and returns the transfer to run.
func (s *Service) prepareGroup(source string, steps []CampaignStep, image []byte, group *CampaignGroup) (run func() error, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != "" {
		return nil, ErrBusy
	}
	if s.stationKey == nil || !address.MatchString(source) {
		return nil, errors.New("station keys or controller identity unavailable")
	}
	dir := filepath.Join(s.root, "campaign", "group-"+steps[0].SHA256[:16])
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	pause := filepath.Join(dir, "pause.request")
	if err = os.Remove(pause); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	open, clock := s.openPort, s.engineClock
	if open == nil {
		open, clock = openOTAPort, wallClock{}
	}
	log, err := os.OpenFile(filepath.Join(dir, "transfer.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			log.Close()
		}
	}()
	encoder := json.NewEncoder(log)
	emit := func(name string, fields map[string]any) {
		event := map[string]any{"time": float64(clock.Now().UnixMilli()) / 1000, "event": name}
		for k, v := range fields {
			event[k] = v
		}
		_ = encoder.Encode(event)
	}
	g := &groupTransfer{image: image}
	var bridgePort string
	names := []string{source}
	for _, step := range steps {
		cfg, err := s.load(step.Target)
		if err != nil {
			return nil, err
		}
		signed, secret, err := s.stationKey(step.Target)
		if err != nil {
			return nil, fmt.Errorf("%s needs a stored control key: %w", step.Target, err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(secret)
		if err != nil || len(raw) != 32 || !address.MatchString(signed) {
			return nil, fmt.Errorf("%s has no usable control key", step.Target)
		}
		for _, name := range names {
			if strings.EqualFold(name, signed) {
				return nil, fmt.Errorf("%s shares the signed identity %s with another station of the group", step.Target, signed)
			}
		}
		model := cfg.TargetBoard
		if step.Options.DepotSlot != 0 && step.Options.ImageBoard != "" {
			model = step.Options.ImageBoard
		}
		board, err := TargetBoard(model)
		if err != nil {
			return nil, err
		}
		var manifest []byte
		if !step.Options.Unsigned {
			if manifest, err = s.signImage(image, board.ID, step.ExpectedVersion); err != nil {
				return nil, err
			}
		}
		counter := filepath.Join(s.root, "counters", key(source+"\x00"+signed)+".counter")
		if err = os.MkdirAll(filepath.Dir(counter), 0700); err != nil {
			return nil, err
		}
		bridgePort = cfg.Bridge
		names = append(names, step.Target, signed)
		g.members = append(g.members, &groupMember{name: step.Target, discard: step.Options.ReplaceExisting, engine: &nativeEngine{
			preparation: preparationConfig{Signer: s.signer, Recipient: step.Target, roles: s.relayRoles}, prepareRouting: s.signer != nil,
			clock: clock, key: raw, source: source, target: signed, normal: cfg.Normal, transfer: cfg.Transfer, savedNormal: cfg.Normal,
			counterFile: counter, pauseFile: pause, event: emit, boardID: board.ID, depotSlot: step.Options.DepotSlot - 1, signedManifest: manifest}})
	}
	g.lead = g.members[0].engine
	g.progress = func(name string, written uint32, left error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range group.Members {
			if m := &group.Members[i]; m.Target == name {
				m.Written = int(written)
				if left != nil {
					m.Error = left.Error()
				}
			}
		}
		if left == nil {
			// The previous candidate is gone. Its own update must now keep
			// what this station received with the group.
			for i := range s.campaign.Steps {
				if step := &s.campaign.Steps[i]; step.Target == name && step.SHA256 == group.SHA256 {
					step.Options.ReplaceExisting = false
				}
			}
		}
		_ = s.saveCampaign()
	}
	s.active, s.groupNames, s.groupDir, s.campaign.Group = "group", names, dir, group
	return func() error {
		defer log.Close()
		br, err := openBridge(bridgePort, open, clock, emit)
		if err != nil {
			return err
		}
		for _, m := range g.members {
			m.engine.bridge = br
		}
		err = g.run()
		// The lead only restores the controller here: run already sent every
		// station back to its service profile.
		g.lead.fast = false
		if err = errors.Join(err, g.lead.close()); err != nil {
			emit("engine_failed", map[string]any{"error": err.Error()})
		}
		return err
	}, nil
}

// pauseGroup stops the shared transfer. Stations keep their pages.
func (s *Service) pauseGroup() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.groupDir == "" {
		return nil
	}
	return write(filepath.Join(s.groupDir, "pause.request"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"))
}
