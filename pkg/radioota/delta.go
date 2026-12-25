package radioota

import (
	"bytes"
	"crypto/ed25519"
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

	"github.com/chrissnell/graywolf/pkg/otadelta"
)

const (
	deltasFolder = "deltas"
	basesFolder  = "bases"
	// Patch room on the station: the delta0 partition of table P2 on 4 MB
	// boards, one image depot slot on 8 MB boards.
	deltaRoomTTGO = 0x38000
	deltaRoom8MB  = 0x1E0000
)

// ErrUnknownBase: Graywolf does not hold the image the station runs.
var ErrUnknownBase = errors.New("Graywolf does not hold the firmware this station runs")

// DeltaPackage describes a created patch. Fits false means that the complete
// image is the only choice for this update.
type DeltaPackage struct {
	BaseSHA256 string `json:"base_sha256"`
	SHA256     string `json:"sha256"`
	ImageSize  int    `json:"image_size"`
	PatchSize  int    `json:"patch_size"`
	Room       int    `json:"room"`
	Fits       bool   `json:"fits"`
	NeedsP2    bool   `json:"needs_p2"`
	Manifest   string `json:"manifest"`
}

func deltaRoom(model string) int {
	if model == "ttgo-lora32-v21" {
		return deltaRoomTTGO
	}
	return deltaRoom8MB
}

// runningImage is the SHA-256 the station itself reported in the last attempt.
func (j *Job) runningImage() string {
	if j == nil {
		return ""
	}
	for _, p := range []*BootProof{j.Final, j.RouteProof} {
		if p != nil && p.Pending != nil && !*p.Pending && p.Running == p.Boot && validImageSHA(p.ImageSHA) {
			return strings.ToLower(p.ImageSHA)
		}
	}
	return ""
}

func validImageSHA(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && !bytes.Equal(b, make([]byte, sha256.Size))
}

// findImage returns the image with this SHA-256: a base the operator supplied
// or the image of an earlier transfer.
func (s *Service) findImage(sum string) ([]byte, error) {
	paths := []string{filepath.Join(s.root, basesFolder, sum+".bin")}
	jobs, _ := filepath.Glob(filepath.Join(s.root, "transfers", "*", "job.json"))
	for _, path := range jobs {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var j struct {
			SHA256 string `json:"sha256"`
		}
		if json.Unmarshal(b, &j) == nil && j.SHA256 == sum {
			paths = append(paths, filepath.Join(filepath.Dir(path), "firmware.bin"))
		}
	}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if got := sha256.Sum256(b); hex.EncodeToString(got[:]) == sum {
			return b, nil
		}
	}
	return nil, ErrUnknownBase
}

// checkBase refuses a base built for another board. Images older than the
// board marker are accepted: the station compares the SHA-256 it runs.
func checkBase(base []byte, model string, board uint32) error {
	if err := ValidateImage(base, model); err != nil {
		return err
	}
	if bytes.Contains(base, []byte(imageBoardMarker)) {
		if marked, err := ImageBoard(base); err != nil {
			return err
		} else if marked != board {
			return fmt.Errorf("the base is built for %s, not for %s", boardName(marked), boardName(board))
		}
	}
	return nil
}

// AddDeltaBase keeps a firmware file as a possible base and returns its SHA-256.
func (s *Service) AddDeltaBase(target string, base []byte) (string, error) {
	cfg, err := s.Settings(target)
	if err != nil {
		return "", err
	}
	board, err := TargetBoard(cfg.TargetBoard)
	if err != nil {
		return "", err
	}
	if err = checkBase(base, cfg.TargetBoard, board.ID); err != nil {
		return "", err
	}
	sum := sha256.Sum256(base)
	name := hex.EncodeToString(sum[:])
	return name, write(filepath.Join(s.root, basesFolder, name+".bin"), base)
}

// CreateDelta builds, checks, signs and keeps the patch from the image the
// station runs to image. baseSHA may name another base; empty, it is the
// running image of the station's last authenticated attempt.
func (s *Service) CreateDelta(target, baseSHA, version string, image []byte) (*DeltaPackage, error) {
	s.deltaMu.Lock()
	defer s.deltaMu.Unlock()
	cfg, err := s.Settings(target)
	if err != nil {
		return nil, err
	}
	board, err := TargetBoard(cfg.TargetBoard)
	if err != nil {
		return nil, err
	}
	if err = ValidateImage(image, cfg.TargetBoard); err != nil {
		return nil, err
	}
	marked, err := ImageBoard(image)
	if err != nil {
		return nil, err
	}
	if marked != board.ID {
		return nil, fmt.Errorf("the image is built for %s, not for the selected %s", boardName(marked), boardName(board.ID))
	}
	baseSHA = strings.ToLower(strings.TrimSpace(baseSHA))
	if baseSHA == "" {
		if baseSHA = s.Status(target).runningImage(); baseSHA == "" {
			return nil, fmt.Errorf("%w: run Check preparation to read it, or select its file", ErrUnknownBase)
		}
	}
	if !validImageSHA(baseSHA) {
		return nil, errors.New("invalid base SHA-256")
	}
	base, err := s.findImage(baseSHA)
	if err != nil {
		return nil, fmt.Errorf("%w (SHA-256 %s): select its file", err, baseSHA)
	}
	if err = checkBase(base, cfg.TargetBoard, board.ID); err != nil {
		return nil, err
	}
	if bytes.Equal(base, image) {
		return nil, errors.New("the station already runs this image")
	}
	raw, err := s.signedDeltaManifest(base, image, board.ID, version, time.Now())
	if err != nil {
		return nil, err
	}
	patch, err := otadelta.Create(base, image)
	if err != nil {
		return nil, err
	}
	container, err := otadelta.Pack(patch)
	if err != nil {
		return nil, err
	}
	// Rebuild from the exact bytes the station will receive.
	unpacked, err := otadelta.Unpack(container)
	if err != nil {
		return nil, err
	}
	if rebuilt, err := otadelta.Apply(base, unpacked); err != nil || !bytes.Equal(rebuilt, image) {
		return nil, errors.New("the created patch does not rebuild the image")
	}
	sum := sha256.Sum256(image)
	if err = write(s.deltaPath(board.ID, sha256.Sum256(base), sum, "patch"), container); err != nil {
		return nil, err
	}
	room := deltaRoom(cfg.TargetBoard)
	return &DeltaPackage{BaseSHA256: baseSHA, SHA256: hex.EncodeToString(sum[:]), ImageSize: len(image), PatchSize: len(container), Room: room,
		Fits: len(container) <= room && len(container) < len(image), NeedsP2: room == deltaRoomTTGO, Manifest: base64.RawURLEncoding.EncodeToString(raw)}, nil
}

func (s *Service) deltaPath(board uint32, base, image [32]byte, kind string) string {
	return filepath.Join(s.root, deltasFolder, fmt.Sprintf("%08x-%x-%x.%s", board, base, image, kind))
}

// createdDelta returns the patch and manifest kept by CreateDelta, checked
// again against the image and version about to be sent.
func (s *Service) createdDelta(baseSHA string, image []byte, board uint32, version string) (patch, manifest []byte, err error) {
	var base [32]byte
	if _, err = hex.Decode(base[:], []byte(baseSHA)); err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(image)
	manifest, err = os.ReadFile(s.deltaPath(board, base, sum, "manifest"))
	if err == nil {
		patch, err = os.ReadFile(s.deltaPath(board, base, sum, "patch"))
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("create the patch for this firmware first")
	}
	if err != nil {
		return nil, nil, err
	}
	m, err := s.checkDeltaManifest(manifest, image, board, version)
	if err != nil {
		return nil, nil, err
	}
	if m.BaseSHA256 != base || len(patch) == 0 || len(patch) >= len(image) {
		return nil, nil, errors.New("the kept patch is not usable: create it again")
	}
	return patch, manifest, nil
}

// deltaRefusal reports whether an engine error explains itself to the operator.
func deltaRefusal(err string) bool {
	for _, prefix := range []string{"this station cannot receive a patch", "the patch (", "the patch storage", "the station could not rebuild",
		"the station keeps another", "the station stopped rebuilding", "the station did not finish rebuilding"} {
		if strings.HasPrefix(err, prefix) {
			return true
		}
	}
	return false
}

// signedDeltaManifest reuses the manifest already issued for the same patch,
// for the same reason as signedManifest: an interrupted transfer resumes
// against the bytes the station kept.
func (s *Service) signedDeltaManifest(base, image []byte, board uint32, version string, now time.Time) ([]byte, error) {
	k, ok, err := s.signingKey()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("a delta update requires the operator signing key")
	}
	priv, err := k.private()
	if err != nil {
		return nil, err
	}
	m := Manifest{KeyID: k.KeyID, Board: board, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true, BaseSHA256: sha256.Sum256(base), Version: version}
	path := s.deltaPath(board, m.BaseSHA256, m.SHA256, "manifest")
	if old, err := os.ReadFile(path); err == nil {
		if prev, err := VerifyManifest(old, k.KeyID, priv.Public().(ed25519.PublicKey)); err == nil {
			m.Issued = prev.Issued
			if prev == m {
				return old, nil
			}
		}
	}
	m.Issued = uint32(now.UTC().Unix())
	raw, err := SignManifest(m, priv)
	if err != nil {
		return nil, err
	}
	return raw, write(path, raw)
}
