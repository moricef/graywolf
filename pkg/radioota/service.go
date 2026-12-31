// Package radioota implements native Go LoRa OTA behind Graywolf's WebUI.
package radioota

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var rfRecipient = regexp.MustCompile(`^[A-Z0-9]{1,6}(-[A-Z0-9]{1,2})?$`)
var address = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,7}$`)
var ErrBusy = errors.New("an OTA transfer is already running")

const MaxImage = 1966080

type Profile struct {
	Frequency uint32 `json:"frequency_hz"`
	Bandwidth uint32 `json:"bandwidth_hz"`
	SF        int    `json:"spreading_factor"`
	CR        int    `json:"coding_rate"`
	Power     int    `json:"power_dbm"`
}

func (p Profile) Valid() bool {
	return p.Frequency >= 420000000 && p.Frequency <= 450000000 && (p.Bandwidth == 7800 || p.Bandwidth == 10400 || p.Bandwidth == 15600 || p.Bandwidth == 20800 || p.Bandwidth == 31250 || p.Bandwidth == 41700 || p.Bandwidth == 62500 || p.Bandwidth == 125000 || p.Bandwidth == 250000 || p.Bandwidth == 500000) && p.SF >= 5 && p.SF <= 12 && p.CR >= 5 && p.CR <= 8 && p.Power >= 2 && p.Power <= 20
}

func validateTargetProfiles(board uint32, service, transfer Profile) error {
	if board == 0x54474732 && (service.SF < 7 || transfer.SF < 7) {
		return errors.New("TTGO LoRa32 V2.1 / SX1278 requires SF7-SF12 for OTA; SF5/SF6 require SX126x radios on the entire route")
	}
	return nil
}

// Board identifies the target firmware variant, independently of the USB controller.
type Board struct {
	ID   uint32
	Chip byte
}

func TargetBoard(model string) (Board, error) {
	switch model {
	case "ttgo-lora32-v21":
		return Board{0x54474732, 0}, nil
	case "heltec-v3":
		return Board{0x484C5633, 9}, nil
	case "qrp-labs-lightgateway-plus":
		return Board{0x51524C50, 9}, nil
	case "lilygo-t-beam-1w":
		return Board{0x54423157, 9}, nil
	default:
		return Board{}, errors.New("select the target board: TTGO LoRa32 V2.1, Heltec V3, QRP Labs LightGateway Plus or LilyGO T-Beam 1W")
	}
}

// Hop is a relay after the first one: its Callsign-SSID (route identity and
// signed control identity) and, when different, its on-air tactical name.
type Hop struct {
	Callsign  string `json:"callsign"`
	Recipient string `json:"recipient,omitempty"`
}

type Settings struct {
	RelayRecipient string `json:"relay_recipient,omitempty"`
	// Chain lists further relays after Via, nearest first, towards the target.
	Chain          []Hop  `json:"chain,omitempty"`
	TargetBoard    string `json:"target_board"`
	Bridge         string `json:"bridge"`
	Via            string `json:"via"`
	RouteSecret    string `json:"route_secret,omitempty"`
	HasRouteSecret bool   `json:"has_route_secret"`
	// RouteKeyFingerprint matches the fingerprint the iGate WebUI shows for its route key.
	RouteKeyFingerprint string `json:"route_key_fingerprint,omitempty"`
	// NetworkKeyFingerprint identifies the network route key Graywolf offers
	// for every relayed route that has no key of its own.
	NetworkKeyFingerprint string   `json:"network_key_fingerprint,omitempty"`
	Normal                Profile  `json:"normal"`
	TargetNormal          *Profile `json:"target_normal,omitempty"`
	Transfer              Profile  `json:"transfer"`
	// Campaigns is the operator's consent to update this station from a campaign.
	Campaigns bool `json:"campaigns,omitempty"`
}

func (s Settings) Validate() error {
	board, err := TargetBoard(s.TargetBoard)
	if err != nil {
		return err
	}
	if strings.HasPrefix(s.Bridge, "/dev/ttyACM") || strings.HasPrefix(s.Bridge, "/dev/ttyUSB") {
		return errors.New("select the controller stable /dev/serial/by-id/ link, not a changing ttyACM/ttyUSB number")
	}
	if strings.TrimSpace(s.Bridge) == "" || strings.ContainsAny(s.Bridge, "\r\n\x00") {
		return errors.New("select the controller USB port for its integrated OTA bridge")
	}
	if s.RelayRecipient != "" && !rfRecipient.MatchString(s.RelayRecipient) {
		return errors.New("invalid relay RF recipient")
	}

	if s.Via != "" && !address.MatchString(s.Via) {
		return errors.New("relay identity must contain 1–8 uppercase letters, digits or hyphens")
	}
	if !s.Normal.Valid() || !s.Transfer.Valid() {
		return errors.New("invalid 70 cm LoRa radio profile (SF5-SF12)")
	}
	if s.TargetNormal != nil && !s.TargetNormal.Valid() {
		return errors.New("invalid target service radio profile")
	}
	service := s.Normal
	if s.TargetNormal != nil {
		service = *s.TargetNormal
	}
	if err := validateTargetProfiles(board.ID, service, s.Transfer); err != nil {
		return err
	}
	if s.TargetNormal != nil && *s.TargetNormal != s.Normal && s.Via == "" {
		return errors.New("different target service profiles currently require a relay")
	}
	if len(s.Chain) > 0 {
		if s.Via == "" {
			return errors.New("enter the first relay before further relays")
		}
		if s.TargetNormal != nil && *s.TargetNormal != s.Normal {
			return errors.New("different service profiles are coordinated through a single relay only")
		}
		if _, err := parseChain(s.chainArg(), "", "", s.Via); err != nil {
			return err
		}
	}
	if s.Via != "" {
		if err := validSecret(s.RouteSecret); err != nil {
			return errors.New("a 43-character route secret is required for relay transfers")
		}
	}
	return nil
}

// chainArg encodes Chain for the engine as CALL[:RFNAME],...
func (s Settings) chainArg() string {
	var items []string
	for _, h := range s.Chain {
		item := h.Callsign
		if h.Recipient != "" && h.Recipient != h.Callsign {
			item += ":" + h.Recipient
		}
		items = append(items, item)
	}
	return strings.Join(items, ",")
}
func validSecret(s string) error {
	b, e := base64.RawURLEncoding.DecodeString(s)
	if e != nil || len(b) != 32 {
		return errors.New("invalid device secret")
	}
	return nil
}

// ValidateImage checks the chip family; the authenticated receiver additionally
// checks the board ID in the manifest. ESP32-S3 alone cannot distinguish Heltec/QRP.
func ValidateImage(b []byte, model string) error {
	board, err := TargetBoard(model)
	if err != nil {
		return err
	}
	if len(b) < 256 || len(b) > MaxImage || b[0] != 0xe9 || b[12] != board.Chip || b[13] != 0 || !bytes.Equal(b[32:36], []byte{0x32, 0x54, 0xcd, 0xab}) {
		return fmt.Errorf("select an OTA application firmware.bin for %s (wrong image format, size or ESP32 chip family)", model)
	}
	return nil
}

// Options apply only to this attempt. Destructive replacement is never inferred.
type Options struct {
	DeltaManifest          *[manifestBytes]byte `json:"-"`
	SharedRelayRF          string               `json:"-"`
	PrepareRoute           bool                 `json:"prepare_route"`
	PreflightOnly          bool                 `json:"preflight_only"`
	ExpectedVersion        string               `json:"expected_version"`
	ReplaceExisting        bool                 `json:"replace_existing"`
	RequireOffline         bool                 `json:"require_offline"`
	ExerciseConfirmTimeout bool                 `json:"exercise_confirm_timeout"`
	// ServeFrom names, as heard on the air, a station that runs this exact
	// image and sends it to the target itself; Graywolf only authorises.
	ServeFrom string `json:"serve_from,omitempty"`
	// DepotSlot 1 or 2 stores the image in that slot of the station's image
	// depot (8 MB boards) without installing it; 0 installs it as usual.
	// ImageBoard is the board the image is built for, when it is not the station's.
	DepotSlot  int    `json:"depot_slot,omitempty"`
	ImageBoard string `json:"image_board,omitempty"`
	// Unsigned sends no manifest even when a signing key is installed: for
	// images built before signed manifests. A station that requires
	// signatures refuses such a transfer.
	Unsigned bool `json:"unsigned,omitempty"`
	// DeltaBase sends the patch already created by CreateDelta from the image
	// with this SHA-256, instead of the complete image. DeltaSlot is the depot
	// slot that holds it on 8 MB boards (1 or 2); 4 MB boards have one patch area.
	DeltaBase string `json:"delta_base,omitempty"`
	DeltaSlot int    `json:"delta_slot,omitempty"`
	// AllowOlder accepts an image older than the one the station runs.
	AllowOlder bool `json:"allow_older,omitempty"`
}

func (o Options) Validate() error {
	if o.DeltaManifest != nil && (!o.PreflightOnly || !o.PrepareRoute || o.ReplaceExisting || o.Unsigned || o.DepotSlot != 0 || o.ServeFrom != "" || o.ImageBoard != "" || o.ExerciseConfirmTimeout) {
		return errors.New("a signed 168-byte delta manifest is only allowed for a preparation check against the target")
	}
	if o.DeltaBase != "" && (!validImageSHA(o.DeltaBase) || o.DeltaManifest != nil || o.PreflightOnly || o.Unsigned || o.DepotSlot != 0 || o.ServeFrom != "" || o.ImageBoard != "") {
		return errors.New("a patch is signed, sent by this controller and installed on the target")
	}
	if o.DeltaSlot < 0 || o.DeltaSlot > 2 || o.DeltaSlot != 0 && o.DeltaBase == "" {
		return errors.New("delta slot must be 1 or 2 and goes with a patch")
	}
	if o.ExpectedVersion == "" || len(o.ExpectedVersion) > 40 {
		return errors.New("enter the expected firmware version (1–40 ASCII characters)")
	}
	for _, c := range []byte(o.ExpectedVersion) {
		if c < 32 || c > 126 {
			return errors.New("expected firmware version must be printable ASCII")
		}
	}
	return nil
}

type BootProof struct {
	Pending  *bool  `json:"pending"`
	Running  uint32 `json:"running"`
	Boot     uint32 `json:"boot"`
	Version  string `json:"version"`
	ImageSHA string `json:"image_sha"`
}

// Runner exists so the complete WebUI lifecycle can be tested without opening hardware.
type Runner func(args []string, output io.Writer) error

type Job struct {
	DeltaBaseSHA256 string `json:"delta_base_sha256,omitempty"`
	// PatchSize: a patch was sent instead of the complete image.
	PatchSize int `json:"patch_size,omitempty"`
	// CompressedSize: the image went as compressed pages of this total size.
	CompressedSize int `json:"compressed_size,omitempty"`
	// DepotUnanswered: the serving station did not list its depot, so the image
	// went uncompressed even if that station keeps it compressed.
	DepotUnanswered bool `json:"depot_unanswered,omitempty"`
	// SignedKeyID names the operator key of the manifest sent (0: unsigned).
	// ManifestAccepted: the station verified it. ManifestUnsupported: its
	// firmware predates signed manifests and received the image unsigned.
	SignedKeyID               byte            `json:"signed_key_id,omitempty"`
	ManifestAccepted          bool            `json:"manifest_accepted,omitempty"`
	ManifestUnsupported       bool            `json:"manifest_unsupported,omitempty"`
	ServeWatching             bool            `json:"serve_watching,omitempty"`
	ServeReport               uint32          `json:"serve_report,omitempty"`
	ServeRepairs              uint32          `json:"serve_repairs,omitempty"`
	RelayServiceRestored      bool            `json:"relay_service_restored"`
	TargetServiceVerified     bool            `json:"target_service_verified"`
	ControllerServiceRestored bool            `json:"controller_service_restored"`
	RouteProof                *BootProof      `json:"route_proof,omitempty"`
	Depot                     *DepotInventory `json:"depot,omitempty"`
	RolesChanged              []string        `json:"roles_changed,omitempty"`
	// RelaysCleared: relays of the previous route switched off by this one.
	// RelaysKept: those that did not confirm it and may still repeat orders.
	RelaysCleared       []string   `json:"relays_cleared,omitempty"`
	RelaysKept          []string   `json:"relays_kept,omitempty"`
	Relay               string     `json:"relay,omitempty"`
	ServeFrom           string     `json:"serve_from,omitempty"`
	RelayRecipient      string     `json:"relay_recipient,omitempty"`
	Chain               []Hop      `json:"chain,omitempty"`
	RouteAuthenticated  bool       `json:"route_authenticated"`
	SessionReleased     bool       `json:"session_released"`
	PreflightVerified   bool       `json:"preflight_verified"`
	Engine              string     `json:"engine"`
	BoardID             uint32     `json:"board_id"`
	TargetBoard         string     `json:"target_board"`
	Source              string     `json:"source"`
	SignedTarget        string     `json:"signed_target"`
	ExpectedVersion     string     `json:"expected_version"`
	BlockSize           int        `json:"block_size"`
	Options             Options    `json:"options"`
	PostInstallVerified bool       `json:"post_install_verified"`
	Final               *BootProof `json:"final,omitempty"`
	ID                  string     `json:"id"`
	Target              string     `json:"target"`
	State               string     `json:"state"`
	Phase               string     `json:"phase"`
	Written             int        `json:"written"`
	Total               int        `json:"total"`
	SHA256              string     `json:"sha256"`
	Error               string     `json:"error,omitempty"`
	CanPause            bool       `json:"can_pause"`
	Started             time.Time  `json:"started"`
	dir                 string
	confirmed           bool
	depotStored         bool
	bootProof           *BootProof
	rollbackObserved    bool
	offlineBefore       bool
	offlineAfter        bool
}
type Service struct {
	mu         sync.Mutex
	deltaMu    sync.Mutex // one patch at a time: creation is CPU and memory heavy
	root       string
	runner     Runner
	signer     CommandSigner
	relayRoles *relayRoles
	controlKey func(string, string) (string, error)
	stationKey func(string) (string, string, error)
	jobs       map[string]*Job
	active     string
	launcher   Launcher
	campaign   *Campaign
	// campaignLoop: the runner goroutine has not returned yet.
	campaignLoop  bool
	groupLauncher GroupLauncher
	groupTried    map[string]bool // images already sent to a group in this run
	groupNames    []string        // stations of the running group transfer
	groupDir      string
	// Replaced by the tests; nil opens the real port.
	openPort    func(string) (otaPort, error)
	engineClock engineClock
}

func (s *Service) SetControlKeyResolver(resolve func(string, string) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.controlKey = resolve
}

// SetStationKeyResolver returns, for a station named on the air, the signed
// identity and secret of its stored control key.
func (s *Service) SetStationKeyResolver(resolve func(string) (string, string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stationKey = resolve
}

func New(root string, runner Runner) *Service {
	s := &Service{root: root, runner: runner, jobs: make(map[string]*Job)}
	paths, _ := filepath.Glob(filepath.Join(root, "transfers", "*", "job.json"))
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var j Job
		if json.Unmarshal(b, &j) != nil {
			continue
		}
		j.dir = filepath.Dir(path)
		if j.State == "running" {
			j.State = "interrupted"
			j.CanPause = false
			j.Error = "Graywolf restarted during this update. Its completion has not been confirmed."
		}
		if old := s.jobs[j.Target]; old == nil || j.Started.After(old.Started) {
			copy := j
			s.jobs[j.Target] = &copy
		}
	}
	s.relayRoles = openRelayRoles(root, s.jobs)
	s.loadCampaign()
	return s
}
func key(target string) string { s := sha256.Sum256([]byte(target)); return hex.EncodeToString(s[:]) }
func write(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".ota-")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tmp, path)
}
func (s *Service) load(target string) (Settings, error) {
	var cfg Settings
	b, e := os.ReadFile(filepath.Join(s.root, "stations", key(target)+".json"))
	if os.IsNotExist(e) {
		return cfg, nil
	}
	if e != nil {
		return cfg, e
	}
	e = json.Unmarshal(b, &cfg)
	return cfg, e
}
func (s *Service) Settings(target string) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, e := s.load(target)
	cfg.HasRouteSecret = cfg.RouteSecret != ""
	cfg.RouteKeyFingerprint = keyFingerprint(cfg.RouteSecret)
	cfg.NetworkKeyFingerprint = keyFingerprint(s.networkKey())
	cfg.RouteSecret = ""
	return cfg, e
}

// networkKey is the route key shared by the network's relayed routes: the
// first route key saved in Graywolf, offered for every route without one.
func (s *Service) networkKey() string {
	b, err := os.ReadFile(filepath.Join(s.root, "network-route.key"))
	if err != nil || validSecret(strings.TrimSpace(string(b))) != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// RevealRouteKey returns the route key this station's route uses, its own or
// the network key, so the operator can provision it on another board.
func (s *Service) RevealRouteKey(target string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.load(target)
	if err != nil {
		return "", err
	}
	if cfg.RouteSecret != "" {
		return cfg.RouteSecret, nil
	}
	if key := s.networkKey(); key != "" {
		return key, nil
	}
	return "", errors.New("no route key is saved in Graywolf")
}
func (s *Service) Save(target string, cfg Settings) error {
	cfg.Via = strings.ToUpper(strings.TrimSpace(cfg.Via))
	cfg.RelayRecipient = strings.ToUpper(strings.TrimSpace(cfg.RelayRecipient))
	chain := cfg.Chain[:0:0]
	for _, h := range cfg.Chain {
		h.Callsign = strings.ToUpper(strings.TrimSpace(h.Callsign))
		h.Recipient = strings.ToUpper(strings.TrimSpace(h.Recipient))
		if h.Recipient == h.Callsign {
			h.Recipient = ""
		}
		if h.Callsign != "" || h.Recipient != "" {
			chain = append(chain, h)
		}
	}
	cfg.Chain = chain
	if cfg.Via == "" {
		cfg.RelayRecipient = ""
		cfg.Chain = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != "" {
		return ErrBusy
	}
	old, e := s.load(target)
	if e != nil {
		return e
	}
	if cfg.RouteSecret == "" {
		cfg.RouteSecret = old.RouteSecret
	}
	if cfg.RouteSecret == "" && cfg.Via != "" {
		cfg.RouteSecret = s.networkKey()
	}
	cfg.HasRouteSecret = false
	cfg.RouteKeyFingerprint = ""
	cfg.NetworkKeyFingerprint = ""
	if e = cfg.Validate(); e != nil {
		return e
	}
	b, e := json.Marshal(cfg)
	if e != nil {
		return e
	}
	if err := write(filepath.Join(s.root, "stations", key(target)+".json"), b); err != nil {
		return err
	}
	if cfg.RouteSecret != "" && s.networkKey() == "" {
		if err := write(filepath.Join(s.root, "network-route.key"), []byte(cfg.RouteSecret+"\n")); err != nil {
			return err
		}
	}
	if j := s.jobs[target]; j != nil && j.State == "ready" {
		j.State = "stale"
		j.Phase = "stale"
		j.Error = "OTA settings changed after the route check. Check preparation again."
		return s.persist(j)
	}
	return nil
}
func (s *Service) Active() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.active != "" }
func (s *Service) Status(target string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[target]; j != nil {
		copy := *j
		copy.RolesChanged = append([]string{}, j.RolesChanged...)
		copy.RelaysCleared = append([]string{}, j.RelaysCleared...)
		copy.RelaysKept = append([]string{}, j.RelaysKept...)
		return &copy
	}
	return nil
}
func (s *Service) Pause(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[target]
	if j == nil || j.State != "running" || !j.CanPause {
		return errors.New("no pausable transfer for this station")
	}
	if e := write(filepath.Join(j.dir, "pause.request"), []byte("pause\n")); e != nil {
		return e
	}
	j.CanPause = false
	j.Phase = "pausing"
	return nil
}

// RestartServer asks the engine to restart the station serving this target's
// running transfer. The target keeps its durable progress.
func (s *Service) RestartServer(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[target]
	if j == nil || j.State != "running" || j.ServeFrom == "" {
		return errors.New("no served transfer running for this station")
	}
	return write(filepath.Join(j.dir, "restart-server.request"), []byte("restart\n"))
}

func (s *Service) Start(target, source, signedTarget, secret string, image []byte, opts Options) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != "" {
		return nil, ErrBusy
	}
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if !address.MatchString(source) || !address.MatchString(signedTarget) {
		return nil, errors.New("binary OTA needs controller and station Callsign-SSID identities of at most 8 characters")
	}
	if e := validSecret(secret); e != nil {
		return nil, e
	}
	cfg, e := s.load(target)
	if e != nil {
		return nil, e
	}
	if e = cfg.Validate(); e != nil {
		return nil, e
	}
	imageModel := cfg.TargetBoard
	if opts.DepotSlot != 0 {
		if opts.DepotSlot != 1 && opts.DepotSlot != 2 {
			return nil, errors.New("depot slot must be 1 or 2")
		}
		if cfg.TargetBoard == "ttgo-lora32-v21" {
			return nil, errors.New("the image depot exists only on boards with at least 8 MB (Heltec V3, QRP Labs LightGateway Plus, LilyGO T-Beam 1W)")
		}
		if opts.ImageBoard != "" {
			imageModel = opts.ImageBoard
		}
	}
	if e = ValidateImage(image, imageModel); e != nil {
		return nil, e
	}
	board, _ := TargetBoard(imageModel)
	if opts.SharedRelayRF != "" {
		if !address.MatchString(opts.SharedRelayRF) || opts.SharedRelayRF == signedTarget || opts.SharedRelayRF == source || opts.SharedRelayRF == target {
			return nil, errors.New("shared-identity relay needs a distinct tactical routing address of at most 8 characters")
		}
		cfg.Via, cfg.RelayRecipient = opts.SharedRelayRF, opts.SharedRelayRF
	}
	var delta *Manifest
	if opts.DeltaManifest != nil {
		delta, e = s.checkDeltaManifest(opts.DeltaManifest[:], image, board.ID, opts.ExpectedVersion)
		if e != nil {
			return nil, e
		}
	}
	var patch, patchManifest []byte
	if opts.DeltaBase != "" {
		if opts.DeltaSlot == 0 {
			opts.DeltaSlot = 1
		}
		if deltaRoom(cfg.TargetBoard) == deltaRoomTTGO && opts.DeltaSlot != 1 {
			return nil, errors.New("this board has a single patch area")
		}
		if patch, patchManifest, e = s.createdDelta(opts.DeltaBase, image, board.ID, opts.ExpectedVersion); e != nil {
			return nil, e
		}
		if room := deltaRoom(cfg.TargetBoard); len(patch) > room {
			return nil, fmt.Errorf("the patch (%d bytes) exceeds the %d bytes this board reserves: send the complete image", len(patch), room)
		}
	}
	runner := s.runner
	if runner == nil {
		signer := s.signer
		runner = func(args []string, out io.Writer) error {
			return runNative(args, out, openOTAPort, wallClock{}, preparationConfig{Signer: signer, SharedRelayRF: opts.SharedRelayRF, delta: delta, roles: s.relayRoles})
		}
	}
	idBytes := make([]byte, 16)
	if _, e = rand.Read(idBytes); e != nil {
		return nil, e
	}
	id := hex.EncodeToString(idBytes)
	dir := filepath.Join(s.root, "transfers", id)
	files := map[string][]byte{"firmware.bin": image, "target.key": []byte(secret)}
	if delta != nil {
		files["delta-manifest.bin"] = opts.DeltaManifest[:]
		opts.DeltaManifest = nil
	}
	if patch != nil {
		files["patch.bin"], files["manifest.bin"] = patch, patchManifest
	}
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	files["profiles.json"] = profiles
	var serveSigned, serveAddress string
	if opts.ServeFrom != "" {
		rf := strings.ToUpper(strings.TrimSpace(opts.ServeFrom))
		if s.stationKey == nil {
			return nil, errors.New("serving station key resolver is unavailable")
		}
		signed, secret, err := s.stationKey(rf)
		if err != nil {
			return nil, fmt.Errorf("serving station %s needs a stored control key: %w", rf, err)
		}
		if err = validSecret(secret); err != nil {
			return nil, err
		}
		if rf == target || signed == source {
			return nil, errors.New("the serving station must be neither the target nor the controller")
		}
		// The serving station uses its Station-tab callsign, or its tactical
		// name when it shares the target's callsign, as the firmware does.
		serveSigned, serveAddress = signed, signed
		if signed == signedTarget {
			serveAddress = rf
		}
		if !address.MatchString(serveAddress) {
			return nil, errors.New("serving station address must have at most 8 characters")
		}
		// Out of this controller's range, the serving station also relays the
		// signed orders. It must then be the relay next to the target.
		if last, _ := cfg.lastRelay(); last != "" && last != serveAddress {
			return nil, fmt.Errorf("the serving station must be the relay next to the target: make %s the last relay, or clear Served by", serveAddress)
		}
		if cfg.Via != "" && cfg.TargetNormal != nil && *cfg.TargetNormal != cfg.Normal {
			return nil, errors.New("a serving station can relay only to a target on the same service profile")
		}
		files["serve.key"] = []byte(secret)
	}
	if cfg.Via != "" {
		files["route.key"] = []byte(cfg.RouteSecret)
		if cfg.TargetNormal != nil && *cfg.TargetNormal != cfg.Normal {
			if s.controlKey == nil {
				return nil, errors.New("relay control key resolver is unavailable")
			}
			rf := cfg.RelayRecipient
			if rf == "" {
				rf = cfg.Via
			}
			secret, err := s.controlKey(rf, cfg.Via)
			if err != nil {
				return nil, err
			}
			if err = validSecret(secret); err != nil {
				return nil, err
			}
			files["relay.key"] = []byte(secret)
		}
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	for name, b := range files {
		if e = write(filepath.Join(dir, name), b); e != nil {
			os.RemoveAll(dir)
			return nil, e
		}
	}
	counter := filepath.Join(s.root, "counters", key(source+"\x00"+signedTarget)+".counter")
	if e = os.MkdirAll(filepath.Dir(counter), 0700); e != nil {
		os.RemoveAll(dir)
		return nil, e
	}
	args := []string{"--expected-version", opts.ExpectedVersion, "--bridge", cfg.Bridge, "--source", source, "--target", signedTarget, "--key-file", filepath.Join(dir, "target.key"), "--counter-file", counter, "--image", filepath.Join(dir, "firmware.bin"), "--log", filepath.Join(dir, "transfer.jsonl"), "--pause-file", filepath.Join(dir, "pause.request"), "--windowed", "--block-size", "128", "--negotiate-profile", "--radio-profiles", filepath.Join(dir, "profiles.json")}
	if opts.PrepareRoute {
		relayRF := cfg.RelayRecipient
		if relayRF == "" {
			relayRF = cfg.Via
		}
		args = append(args, "--prepare-route", "--recipient", target, "--relay-recipient", relayRF)
	}
	if opts.PreflightOnly {
		args = append(args, "--preflight-only")
	}
	args = append(args, "--board-id", fmt.Sprintf("0x%08X", board.ID))
	if opts.ReplaceExisting {
		args = append(args, "--replace-existing")
	}
	if opts.RequireOffline {
		args = append(args, "--require-offline")
	}
	if opts.AllowOlder {
		args = append(args, "--allow-older")
	}
	if opts.ExerciseConfirmTimeout {
		args = append(args, "--exercise-confirm-timeout")
	}
	if opts.DepotSlot != 0 {
		args = append(args, "--depot-slot", strconv.Itoa(opts.DepotSlot-1))
	}
	if opts.ServeFrom != "" {
		args = append(args, "--serve-from", serveSigned, "--serve-address", serveAddress, "--serve-key-file", filepath.Join(dir, "serve.key"))
	}
	if cfg.Via != "" {
		args = append(args, "--via", cfg.Via, "--route-key-file", filepath.Join(dir, "route.key"))
		if len(cfg.Chain) > 0 {
			args = append(args, "--chain", cfg.chainArg())
		}
		if cfg.TargetNormal != nil && *cfg.TargetNormal != cfg.Normal {
			args = append(args, "--relay-key-file", filepath.Join(dir, "relay.key"))
		}
	}
	var manifestKey byte
	if delta != nil {
		manifestKey = delta.KeyID
	} else if patch != nil {
		args = append(args, "--manifest", filepath.Join(dir, "manifest.bin"), "--delta-patch", filepath.Join(dir, "patch.bin"), "--depot-slot", strconv.Itoa(opts.DeltaSlot-1))
		manifestKey = patchManifest[1]
	} else if !opts.Unsigned {
		signed, err := s.signImage(image, board.ID, opts.ExpectedVersion)
		if err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		if signed != nil {
			if e = write(filepath.Join(dir, "manifest.bin"), signed); e != nil {
				os.RemoveAll(dir)
				return nil, e
			}
			args = append(args, "--manifest", filepath.Join(dir, "manifest.bin"))
			manifestKey = signed[1]
		}
	}
	sum := sha256.Sum256(image)
	j := &Job{SignedKeyID: manifestKey, ServeFrom: opts.ServeFrom, Relay: cfg.Via, RelayRecipient: cfg.RelayRecipient, Chain: cfg.Chain, Engine: "native-go", BoardID: board.ID, TargetBoard: cfg.TargetBoard, Source: source, SignedTarget: signedTarget, ExpectedVersion: opts.ExpectedVersion, BlockSize: 128, Options: opts, ID: id, Target: target, State: "running", Phase: "connecting", Total: len(image), SHA256: hex.EncodeToString(sum[:]), CanPause: true, Started: time.Now().UTC(), dir: dir}
	if delta != nil {
		j.DeltaBaseSHA256 = hex.EncodeToString(delta.BaseSHA256[:])
	}
	if patch != nil {
		// Progress counts the bytes sent over the air.
		j.DeltaBaseSHA256, j.PatchSize, j.Total = strings.ToLower(opts.DeltaBase), len(patch), len(patch)
	}
	s.jobs[target] = j
	s.active = id
	if e = s.persist(j); e != nil {
		s.active = ""
		delete(s.jobs, target)
		os.RemoveAll(dir)
		return nil, e
	}
	go s.run(j, runner, args)
	copy := *j
	return &copy, nil
}

// signImage returns nil without a signing key. With a key, the image must
// carry the board marker of the selected board before it is signed.
func (s *Service) signImage(image []byte, board uint32, version string) ([]byte, error) {
	if _, ok, err := s.signingKey(); err != nil || !ok {
		return nil, err
	}
	marked, err := ImageBoard(image)
	if err != nil {
		return nil, fmt.Errorf("%w; choose \"Send unsigned\" only for a station that does not require signatures", err)
	}
	if marked != board {
		return nil, fmt.Errorf("the image is built for %s, not for the selected %s", boardName(marked), boardName(board))
	}
	return s.signedManifest(image, board, version, time.Now())
}

func (s *Service) persist(j *Job) error {
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	return write(filepath.Join(j.dir, "job.json"), b)
}
func (s *Service) run(j *Job, runner Runner, args []string) {
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { e := runner(args, writer); writer.Close(); done <- e }()
	scan := bufio.NewScanner(reader)
	scan.Buffer(make([]byte, 4096), 65536)
	// Engine output is private on disk; only selected fields reach the browser.
	log, logErr := os.OpenFile(filepath.Join(j.dir, "client-output.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if logErr == nil {
		defer log.Close()
	}
	for scan.Scan() {
		line := scan.Bytes()
		if log != nil {
			_, _ = log.Write(append(append([]byte{}, line...), '\n'))
		}
		var event struct {
			Event     string          `json:"event"`
			Report    uint32          `json:"report"`
			Repairs   uint32          `json:"repairs"`
			Op        int             `json:"op"`
			Status    int             `json:"status"`
			Written   int             `json:"written"`
			Container int             `json:"container_bytes"`
			Reply     *BootProof      `json:"reply"`
			Depot     *DepotInventory `json:"depot"`
			Recipient string          `json:"recipient"`
			Message   string          `json:"message"`
			Error     string          `json:"error"`
		}
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		s.mu.Lock()
		oldPhase := j.Phase
		switch event.Event {
		case "rendezvous_established":
			j.Phase = "checking_route"
		case "target_service_verified":
			j.TargetServiceVerified = true
		case "relay_service_restored":
			j.RelayServiceRestored = true
		case "controller_service_restored":
			j.ControllerServiceRestored = true
		case "route_preparation_failed":
			j.Error = event.Message
		case "route_role_configured":
			j.RolesChanged = append(j.RolesChanged, event.Recipient)
		case "unused_relay_cleared":
			j.RelaysCleared = append(j.RelaysCleared, event.Recipient)
		case "unused_relay_kept":
			j.RelaysKept = append(j.RelaysKept, event.Recipient)
		case "route_preparation_starting":
			j.Phase = "preparing_route"
		case "route_roles_observed":
			j.Phase = "checking_route"
		case "route_authenticated":
			j.RouteAuthenticated = true
			j.RouteProof = event.Reply
		case "preflight_releasing_session":
			j.Phase = "releasing_session"
		case "preflight_session_released":
			j.SessionReleased = true
		case "preflight_verified":
			j.PreflightVerified = true
		case "depot_status":
			j.Depot = event.Depot

		case "restoration_unconfirmed":
			j.Phase = "restoration_failed"
			j.Error = "Radio restoration could not be confirmed. Check the retained transfer log before resuming."
		case "protocol_rejected":
			if event.Status == 1 && event.Op != int(opDepotStatus) {
				switch event.Op {
				case 1, 15:
					j.Error = "Station refused the transfer opening (FORMAT). Check target board, manifest, image size and page geometry. Operation details are retained on the Graywolf host."
				case 2, 16:
					j.Error = "Station refused a firmware block (FORMAT). Check block size and offset in the retained transfer log."
				default:
					j.Error = "Station rejected an OTA operation (FORMAT). Check the operation and its parameters in the retained transfer log."
				}
			}

		case "engine_failed":
			// Serving errors name the station and the cause; show them as is.
			if first, _, _ := strings.Cut(event.Error, "\n"); strings.HasPrefix(first, "delta base") || strings.HasPrefix(first, "the station already runs") || deltaRefusal(first) || strings.HasPrefix(first, "serving station") ||
				strings.HasPrefix(first, "target refused the serv") || strings.HasPrefix(first, "neither the target") {
				j.Error = first + "."
			} else if text := manifestRefusal(first); text != "" {
				// Signed-manifest refusals name their cause: show it.
				j.Error = text
			}
		case "compression_refused":
			j.Error = "" // the plain image follows
		case "compressed":
			// Progress counts the bytes sent over the air.
			j.CompressedSize, j.Total = event.Container, event.Container
		case "serve_depot_unanswered":
			j.DepotUnanswered = true
		case "manifest_accepted":
			j.ManifestAccepted = true
		case "manifest_unsupported":
			j.ManifestUnsupported = true
		case "serve_watching":
			j.Phase = "sending"
			j.Written = event.Written
			j.ServeWatching = true
		case "serve_follow_fast":
			j.ServeWatching = false
		case "page_committed", "serve_progress":
			if event.Report > 0 {
				j.ServeReport = event.Report
				j.ServeRepairs = event.Repairs
			}
			j.Written = event.Written
			j.Phase = "sending"
		case "verified":
			j.ServeWatching = false
			j.Phase = "verifying"
		case "delta_stored":
			j.Phase = "applying"
			j.Written = j.Total
		case "activation_starting":
			j.Phase = "confirming"
			j.CanPause = false
		case "boot_pending_confirmation":
			j.Phase = "confirming"
			j.CanPause = false
			j.bootProof = event.Reply
		case "confirmation_withheld":
			j.Phase = "waiting_rollback"
		case "confirmation_timeout_rollback":
			j.rollbackObserved = true
			j.Phase = "reactivating"
		case "offline_before_update":
			j.offlineBefore = true
		case "offline_after_update":
			j.offlineAfter = true
		case "depot_stored":
			j.depotStored = true
			j.Phase = "stored"
		case "radio_confirmed":
			j.confirmed = validBootProof(event.Reply, j) && sameBoot(event.Reply, j.bootProof)
			j.Phase = "checking_installation"
		case "post_install_verified":
			j.PostInstallVerified = j.confirmed && validBootProof(event.Reply, j) && sameBoot(event.Reply, j.bootProof)
			if j.PostInstallVerified {
				j.Final = event.Reply
			}
		case "operator_paused":
			j.Phase = "paused"
		case "link_lost", "waiting_for_profile_recovery", "controller_tx_refused", "serve_interrupted":
			j.Phase = "recovering"
		case "repair_page":
			j.Phase = "repairing"
		}
		if oldPhase != j.Phase || event.Event == "page_committed" || event.Event == "serve_progress" || event.Event == "serve_follow_fast" || event.Event == "serve_watching" || strings.HasPrefix(event.Event, "preflight_") || strings.HasPrefix(event.Event, "route_") || strings.HasPrefix(event.Event, "unused_relay_") {
			_ = s.persist(j)
		}
		s.mu.Unlock()
	}
	reader.Close()
	err := <-done
	s.mu.Lock()
	defer s.mu.Unlock()
	j.CanPause = false
	j.ServeWatching = false
	if err == nil && j.DeltaBaseSHA256 != "" && (j.RouteProof == nil || j.RouteProof.ImageSHA != j.DeltaBaseSHA256 || j.Options.PreflightOnly == (j.PatchSize != 0)) {
		j.Error = "Delta base did not match the authenticated running image."
		err = errors.New(j.Error)
	}
	if err == nil && j.Options.PreflightOnly && j.RouteAuthenticated && j.SessionReleased && j.PreflightVerified {
		j.State = "ready"
		j.Phase = "ready"
	} else if err == nil && j.Options.DepotSlot != 0 && j.depotStored {
		j.State = "succeeded"
		j.Phase = "stored"
		j.Written = j.Total
	} else if err == nil && j.confirmed && j.PostInstallVerified && (!j.Options.RequireOffline || j.offlineBefore && j.offlineAfter) && (!j.Options.ExerciseConfirmTimeout || j.rollbackObserved) {
		j.State = "succeeded"
		j.Phase = "confirmed"
		j.Written = j.Total
	} else if j.Phase == "paused" {
		j.State = "paused"
	} else {
		restorationFailed := j.Phase == "restoration_failed"
		j.State = "failed"
		j.Phase = "failed"
		if j.Error == "" {
			j.Error = "Update not completed. Transfer details are retained on the Graywolf host."
		}
		if j.confirmed {
			j.Error = "The new firmware was confirmed over radio, but final engine checks did not complete."
			if j.PostInstallVerified && restorationFailed {
				j.Error = "The new firmware is installed and verified. The return of the controller or relay to normal service could not be confirmed: check it before the next update."
			}
		}
	}
	if scan.Err() != nil {
		j.State = "failed"
		j.Error = "OTA engine output could not be read"
	}
	_ = s.persist(j)
	s.active = ""
	_ = os.Remove(filepath.Join(j.dir, "target.key"))
	_ = os.Remove(filepath.Join(j.dir, "route.key"))
}

func validBootProof(p *BootProof, j *Job) bool {
	return p != nil && p.Pending != nil && !*p.Pending && p.Running != 0 && p.Running == p.Boot && p.Version == j.ExpectedVersion && p.ImageSHA == j.SHA256
}
func sameBoot(p, boot *BootProof) bool {
	return p != nil && boot != nil && boot.Pending != nil && *boot.Pending && p.Running == boot.Running && p.Boot == boot.Boot && p.Version == boot.Version && p.ImageSHA == boot.ImageSHA
}

func (s *Service) SetCommandSigner(signer CommandSigner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signer = signer
}
func (s *Service) OwnsTarget(target string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range s.groupNames {
		if strings.EqualFold(name, target) {
			return true
		}
	}
	for _, j := range s.jobs {
		if j.ID == s.active {
			names := []string{j.Source, j.Target, j.SignedTarget, j.Relay, j.RelayRecipient}
			for _, h := range j.Chain {
				names = append(names, h.Callsign, h.Recipient)
			}
			for _, name := range names {
				if name != "" && strings.EqualFold(name, target) {
					return true
				}
			}
		}
	}
	return false
}

// keyFingerprint is remoteactions.KeyFingerprint for the route key: first
// 3 bytes of SHA-256 over the 32 decoded bytes, 6 hex digits, "" if invalid.
func keyFingerprint(key string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil || len(decoded) != 32 {
		return ""
	}
	sum := sha256.Sum256(decoded)
	return hex.EncodeToString(sum[:3])
}
