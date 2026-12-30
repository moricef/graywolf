package radioota

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// A campaign updates several stations one after the other. Only one update is
// on the air at a time, so at most one station and its relays leave the APRS
// channel. The first update that is not confirmed stops the campaign.

const (
	CampaignDraft   = "draft"
	CampaignRunning = "running"
	CampaignPaused  = "paused"
	CampaignStopped = "stopped"
	CampaignDone    = "done"

	StepPending   = "pending"
	StepRunning   = "running"
	StepSucceeded = "succeeded"
	StepFailed    = "failed"

	maxCampaignSteps = 32
)

var (
	// campaignSettle lets station sessions expire and beacons go out between
	// two updates; campaignPoll is how often the runner looks at its state.
	campaignSettle = 70 * time.Second
	campaignPoll   = time.Second

	ErrCampaignRunning = errors.New("the campaign is running: pause it first")
	ErrNoCampaign      = errors.New("no campaign")
)

type CampaignStep struct {
	Target          string     `json:"target"`
	SHA256          string     `json:"sha256"`
	ExpectedVersion string     `json:"expected_version"`
	Options         Options    `json:"options"`
	State           string     `json:"state"`
	JobID           string     `json:"job_id,omitempty"`
	Error           string     `json:"error,omitempty"`
	Started         *time.Time `json:"started,omitempty"`
	Finished        *time.Time `json:"finished,omitempty"`
	// ServedBy: the relay updated before it, chosen to send the image.
	ServedBy string `json:"served_by,omitempty"`
}

type Campaign struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// From and To ("HH:MM", local time) bound when an update may start. Both
	// empty: any time. An update already started is not interrupted.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Broadcast sends an image once to the stations that take the same one,
	// before their individual updates.
	Broadcast bool `json:"broadcast,omitempty"`
	// Cascade updates the relays before the stations behind them; each target
	// then gets its image from the relay next to it, when it holds the same one.
	Cascade bool           `json:"cascade,omitempty"`
	Group   *CampaignGroup `json:"group,omitempty"`
	Created time.Time      `json:"created"`
	Steps   []CampaignStep `json:"steps"`
}

// Launcher starts one update with the stored credentials of its target.
type Launcher func(target string, image []byte, opts Options) (*Job, error)

func (s *Service) SetLauncher(l Launcher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.launcher = l
}

func (s *Service) campaignPath() string { return filepath.Join(s.root, "campaign", "campaign.json") }
func (s *Service) campaignImage(sum string) string {
	return filepath.Join(s.root, "campaign", sum+".bin")
}

// loadCampaign never resumes by itself: after a restart the operator decides.
func (s *Service) loadCampaign() {
	b, err := os.ReadFile(s.campaignPath())
	if err != nil {
		return
	}
	var c Campaign
	if json.Unmarshal(b, &c) != nil {
		return
	}
	if c.State == CampaignRunning {
		c.State, c.Error = CampaignStopped, "Graywolf restarted during the campaign. Check the station being updated, then resume."
		for i := range c.Steps {
			if c.Steps[i].State == StepRunning {
				c.Steps[i].State, c.Steps[i].Error = StepFailed, "interrupted by the restart of Graywolf"
			}
		}
		if c.Group != nil && c.Group.State == "running" {
			c.Group.State, c.Group.Error = "failed", "interrupted by the restart of Graywolf"
		}
	}
	s.campaign = &c
}

// saveCampaign is called with s.mu held.
func (s *Service) saveCampaign() error {
	b, err := json.Marshal(s.campaign)
	if err != nil {
		return err
	}
	return write(s.campaignPath(), b)
}

func (c *Campaign) copy() *Campaign {
	out := *c
	out.Steps = append([]CampaignStep{}, c.Steps...)
	if c.Group != nil {
		group := *c.Group
		group.Members = append([]CampaignGroupMember{}, c.Group.Members...)
		out.Group = &group
	}
	return &out
}

func (s *Service) Campaign() *Campaign {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.campaign == nil {
		return nil
	}
	return s.campaign.copy()
}

// AddCampaignStep queues one update with the options of the update window.
func (s *Service) AddCampaignStep(target string, image []byte, opts Options) (*Campaign, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if opts.PreflightOnly || opts.ExerciseConfirmTimeout {
		return nil, errors.New("a campaign only installs or stores images")
	}
	cfg, err := s.Settings(target)
	if err != nil {
		return nil, err
	}
	if !cfg.Campaigns {
		return nil, fmt.Errorf("allow campaigns in the OTA settings of %s first", target)
	}
	model := cfg.TargetBoard
	if opts.DepotSlot != 0 && opts.ImageBoard != "" {
		model = opts.ImageBoard
	}
	if err = ValidateImage(image, model); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(image)
	name := hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.campaign != nil && s.campaign.State == CampaignRunning {
		return nil, ErrCampaignRunning
	}
	if s.campaign == nil || s.campaign.State == CampaignDone {
		id := make([]byte, 8)
		if _, err = rand.Read(id); err != nil {
			return nil, err
		}
		s.campaign = &Campaign{ID: hex.EncodeToString(id), State: CampaignDraft, Created: time.Now().UTC()}
	}
	if len(s.campaign.Steps) >= maxCampaignSteps {
		return nil, fmt.Errorf("a campaign holds at most %d updates", maxCampaignSteps)
	}
	for _, step := range s.campaign.Steps {
		if step.Target == target && step.SHA256 == name && step.State != StepSucceeded && step.Options.DepotSlot == opts.DepotSlot {
			return nil, fmt.Errorf("%s already has this image in the campaign", target)
		}
	}
	if err = write(s.campaignImage(name), image); err != nil {
		return nil, err
	}
	s.campaign.Steps = append(s.campaign.Steps, CampaignStep{Target: target, SHA256: name, ExpectedVersion: opts.ExpectedVersion, Options: opts, State: StepPending})
	if err = s.saveCampaign(); err != nil {
		return nil, err
	}
	return s.campaign.copy(), nil
}

func validHour(v string) bool {
	_, err := time.Parse("15:04", v)
	return err == nil && len(v) == 5
}

// StartCampaign starts or resumes. A failed step is tried again.
func (s *Service) StartCampaign(from, to string, broadcast, cascade bool) (*Campaign, error) {
	if (from != "" || to != "") && (!validHour(from) || !validHour(to) || from == to) {
		return nil, errors.New("enter two different times as HH:MM, or leave both empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.campaign
	if c == nil {
		return nil, ErrNoCampaign
	}
	if s.launcher == nil {
		return nil, errors.New("campaigns are unavailable")
	}
	if c.State == CampaignRunning || s.campaignLoop {
		return nil, errors.New("the campaign is still running")
	}
	left := false
	for i := range c.Steps {
		if c.Steps[i].State == StepFailed {
			c.Steps[i].State, c.Steps[i].Error, c.Steps[i].JobID = StepPending, "", ""
			c.Steps[i].Started, c.Steps[i].Finished, c.Steps[i].ServedBy = nil, nil, ""
		}
		left = left || c.Steps[i].State == StepPending
	}
	if !left {
		return nil, errors.New("the campaign has no update left")
	}
	c.State, c.Error, c.From, c.To = CampaignRunning, "", from, to
	c.Broadcast, c.Group, s.groupTried = broadcast, nil, map[string]bool{}
	if c.Cascade = cascade; cascade {
		s.orderCascade(c)
	}
	if err := s.saveCampaign(); err != nil {
		c.State = CampaignPaused
		return nil, err
	}
	s.campaignLoop = true
	go s.runCampaign()
	return c.copy(), nil
}

// PauseCampaign lets the running update finish. With now, that update is also
// paused if its transfer can still be.
func (s *Service) PauseCampaign(now bool) (*Campaign, error) {
	s.mu.Lock()
	c := s.campaign
	if c == nil {
		s.mu.Unlock()
		return nil, ErrNoCampaign
	}
	target := ""
	if c.State == CampaignRunning {
		c.State = CampaignPaused
	}
	for _, step := range c.Steps {
		if step.State == StepRunning {
			target = step.Target
		}
	}
	err := s.saveCampaign()
	out := c.copy()
	s.mu.Unlock()
	if err == nil && now {
		err = s.pauseGroup()
	}
	if err == nil && now && target != "" {
		err = s.Pause(target)
	}
	return out, err
}

// RemoveCampaign forgets the campaign. The images it kept go with it.
func (s *Service) RemoveCampaign() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.campaign == nil {
		return ErrNoCampaign
	}
	if s.campaign.State == CampaignRunning || s.campaignLoop {
		return ErrCampaignRunning
	}
	s.campaign = nil
	return os.RemoveAll(filepath.Dir(s.campaignPath()))
}

func inHours(from, to string, now time.Time) bool {
	if from == "" {
		return true
	}
	t := now.Format("15:04")
	if from < to {
		return t >= from && t < to
	}
	return t >= from || t < to // across midnight
}

func (s *Service) runCampaign() {
	defer func() {
		s.mu.Lock()
		s.campaignLoop = false
		s.mu.Unlock()
	}()
	var settled time.Time
	for {
		s.mu.Lock()
		c := s.campaign
		if c.State != CampaignRunning {
			s.mu.Unlock()
			return
		}
		index := -1
		for i := range c.Steps {
			if c.Steps[i].State == StepPending {
				index = i
				break
			}
		}
		if index < 0 {
			c.State = CampaignDone
			_ = s.saveCampaign()
			s.mu.Unlock()
			return
		}
		if s.active != "" || time.Now().Before(settled) || !inHours(c.From, c.To, time.Now()) {
			s.mu.Unlock()
			time.Sleep(campaignPoll)
			continue
		}
		if steps := s.groupSteps(c, index); steps != nil {
			launch := s.groupLauncher
			s.mu.Unlock()
			if err := s.runCampaignGroup(steps, launch); errors.Is(err, ErrBusy) {
				time.Sleep(campaignPoll)
				continue
			}
			settled = time.Now().Add(campaignSettle)
			continue
		}
		step, launch, image := c.Steps[index], s.launcher, s.campaignImage(c.Steps[index].SHA256)
		served := ""
		if c.Cascade {
			served = s.cascadeServer(c, step)
		}
		s.mu.Unlock()

		var job *Job
		err := errNotServed
		if served != "" {
			byRelay := step
			byRelay.Options.ServeFrom = served
			job, err = s.launchStep(byRelay, launch, image)
		}
		if err != nil && !errors.Is(err, ErrBusy) { // refused before any transmission
			served = ""
			job, err = s.launchStep(step, launch, image)
		}
		if errors.Is(err, ErrBusy) { // a manual update started in between
			time.Sleep(campaignPoll)
			continue
		}
		started := time.Now().UTC()
		s.updateStep(index, func(x *CampaignStep) {
			x.Started, x.ServedBy = &started, served
			if err == nil {
				x.State, x.JobID = StepRunning, job.ID
			}
		})
		if err == nil {
			err = s.waitJob(step.Target, job.ID)
		}
		finished := time.Now().UTC()
		s.updateStep(index, func(x *CampaignStep) {
			x.Finished, x.State = &finished, StepSucceeded
			if err != nil {
				x.State, x.Error = StepFailed, err.Error()
			}
		})
		if err != nil {
			s.mu.Lock()
			// An update the operator paused leaves the campaign paused.
			if c.State == CampaignRunning {
				c.State = CampaignStopped
			}
			c.Error = step.Target + ": " + err.Error()
			_ = s.saveCampaign()
			s.mu.Unlock()
			return
		}
		settled = time.Now().Add(campaignSettle)
	}
}

func (s *Service) launchStep(step CampaignStep, launch Launcher, path string) (*Job, error) {
	cfg, err := s.Settings(step.Target)
	if err != nil {
		return nil, err
	}
	if !cfg.Campaigns {
		return nil, errors.New("this station no longer allows campaigns")
	}
	image, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(image); hex.EncodeToString(sum[:]) != step.SHA256 {
		return nil, errors.New("the kept firmware file changed: add it again")
	}
	return launch(step.Target, image, step.Options)
}

func (s *Service) updateStep(i int, change func(*CampaignStep)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.campaign.Steps[i])
	_ = s.saveCampaign()
}

func (s *Service) waitJob(target, id string) error {
	for {
		s.mu.Lock()
		j := s.jobs[target]
		if j == nil || j.ID != id {
			s.mu.Unlock()
			return errors.New("the update was replaced by another one")
		}
		state, reason, busy := j.State, j.Error, s.active == id
		s.mu.Unlock()
		if !busy {
			if state == "succeeded" {
				return nil
			}
			if reason == "" {
				reason = "update " + state
			}
			return errors.New(reason)
		}
		time.Sleep(campaignPoll)
	}
}
