package radioota

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Operator-signed package manifest, format v1, as checked by the firmware
// (tools/lora_ota/include/signed_manifest.h). 168 bytes, big-endian:
//
//	0 format 1 · 1 key id · 2 package type (0 complete, 1 delta check only) · 3 flags 0
//	4 board id · 8 final image size · 12 final image SHA-256
//	44 base image SHA-256 (zero for complete images) · 76 issue time (UTC s) · 80 version (24, NUL padded)
//	104 Ed25519 signature of manifestDomain || bytes 0..103
const (
	opManifest            byte   = 43
	manifestBytes                = 168
	manifestSigned               = 104
	manifestVersionMax           = 24
	manifestDomain               = "LORA-APRS-OTA-MANIFEST-v1"
	signedManifestV1      uint32 = 0x534D4601
	signingKeyFormat             = "graywolf-ota-signing-key-v1"
	imageBoardMarker             = "LORA-APRS-OTA-BOARD:"
	signingKeyFile               = "ota-signing-key.json"
	signedManifestsFolder        = "manifests"
)

// Manifest is the signed content. Delta manifests are for local preflight only.
type Manifest struct {
	KeyID      byte
	Board      uint32
	Size       uint32
	SHA256     [32]byte
	Delta      bool
	BaseSHA256 [32]byte
	Issued     uint32
	Version    string
}

func knownBoardID(id uint32) bool {
	return id == 0x54474732 || id == 0x484C5633 || id == 0x51524C50 || id == 0x54423157
}

// validManifestVersion refuses rather than truncates: the firmware compares
// the 24 signed bytes, not a shortened copy.
func validManifestVersion(v string) error {
	if v == "" || len(v) > manifestVersionMax {
		return fmt.Errorf("the signed manifest holds a firmware version of 1–%d ASCII characters; %q has %d", manifestVersionMax, v, len(v))
	}
	for _, c := range []byte(v) {
		if c < 32 || c > 126 {
			return errors.New("firmware version must be printable ASCII")
		}
	}
	return nil
}

func (m Manifest) unsigned() ([]byte, error) {
	if !knownBoardID(m.Board) {
		return nil, fmt.Errorf("unknown board 0x%08x", m.Board)
	}
	if m.Size == 0 {
		return nil, errors.New("empty image")
	}
	if err := validManifestVersion(m.Version); err != nil {
		return nil, err
	}
	b := make([]byte, manifestSigned)
	b[0], b[1] = 1, m.KeyID
	if m.Delta {
		if m.BaseSHA256 == ([32]byte{}) {
			return nil, errors.New("delta manifest requires a base SHA-256")
		}
		b[2] = 1
		copy(b[44:76], m.BaseSHA256[:])
	} else if m.BaseSHA256 != ([32]byte{}) {
		return nil, errors.New("complete image cannot have a base SHA-256")
	}
	binary.BigEndian.PutUint32(b[4:], m.Board)
	binary.BigEndian.PutUint32(b[8:], m.Size)
	copy(b[12:44], m.SHA256[:])
	binary.BigEndian.PutUint32(b[76:], m.Issued)
	copy(b[80:104], m.Version)
	return b, nil
}

func manifestMessage(unsigned []byte) []byte {
	return append([]byte(manifestDomain), unsigned...)
}

// SignManifest returns the 168 bytes sent to the station.
func SignManifest(m Manifest, key ed25519.PrivateKey) ([]byte, error) {
	b, err := m.unsigned()
	if err != nil {
		return nil, err
	}
	return append(b, ed25519.Sign(key, manifestMessage(b))...), nil
}

// ParseManifest checks the fields the firmware checks, without the signature.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if len(b) != manifestBytes {
		return m, fmt.Errorf("signed manifest must be %d bytes", manifestBytes)
	}
	if b[0] != 1 {
		return m, fmt.Errorf("unsupported manifest format %d", b[0])
	}
	if b[2] > 1 || b[3] != 0 {
		return m, errors.New("invalid manifest fields")
	}
	v := b[80:104]
	n := bytes.IndexByte(v, 0)
	if n < 0 {
		n = len(v)
	}
	if !bytes.Equal(v[n:], make([]byte, len(v)-n)) {
		return m, errors.New("manifest version is not NUL padded")
	}
	m = Manifest{KeyID: b[1], Board: binary.BigEndian.Uint32(b[4:]), Size: binary.BigEndian.Uint32(b[8:]), Issued: binary.BigEndian.Uint32(b[76:]), Version: string(v[:n])}
	copy(m.SHA256[:], b[12:44])
	m.Delta = b[2] == 1
	copy(m.BaseSHA256[:], b[44:76])
	if m.Delta == (m.BaseSHA256 == [32]byte{}) {
		return Manifest{}, errors.New("invalid delta base SHA-256 for package type")
	}
	if !knownBoardID(m.Board) || m.Size == 0 {
		return m, errors.New("invalid manifest board or size")
	}
	if err := validManifestVersion(m.Version); err != nil {
		return m, err
	}
	return m, nil
}

// VerifyManifest parses and checks the signature with the given key.
func VerifyManifest(b []byte, keyID byte, pub ed25519.PublicKey) (Manifest, error) {
	m, err := ParseManifest(b)
	if err != nil {
		return m, err
	}
	if m.KeyID != keyID {
		return m, fmt.Errorf("manifest signed with key %d, not key %d", m.KeyID, keyID)
	}
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, manifestMessage(b[:manifestSigned]), b[manifestSigned:]) {
		return m, errors.New("invalid manifest signature")
	}
	return m, nil
}

// checkDeltaManifest binds the signed base to the exact candidate before opening USB.
func (s *Service) checkDeltaManifest(raw []byte, image []byte, board uint32, version string) (*Manifest, error) {
	k, ok, err := s.signingKey()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("delta check requires the operator signing key")
	}
	pub, err := base64.RawURLEncoding.DecodeString(k.PublicKey)
	if err != nil {
		return nil, err
	}
	m, err := VerifyManifest(raw, k.KeyID, pub)
	if err != nil {
		return nil, err
	}
	if !m.Delta {
		return nil, errors.New("expected a signed delta manifest")
	}
	marked, err := ImageBoard(image)
	if err != nil {
		return nil, err
	}
	if marked != board || !m.matchesCandidate(image, board, version) {
		return nil, errors.New("delta manifest does not describe the selected board, final image and version")
	}
	return &m, nil
}

func (m Manifest) matchesCandidate(image []byte, board uint32, version string) bool {
	return m.Board == board && m.Version == version && m.Size == uint32(len(image)) && m.SHA256 == sha256.Sum256(image)
}

// ImageBoard reads the board marker the OTA builds embed. Heltec V3, QRP Labs
// LightGateway Plus and T-Beam 1W share the ESP32-S3 header: the chip check alone
// cannot tell them apart; an image without exactly one marker is not signed.
func ImageBoard(image []byte) (uint32, error) {
	marker := []byte(imageBoardMarker)
	i := bytes.Index(image, marker)
	if i < 0 || i+len(marker)+4 > len(image) {
		return 0, errors.New("this image carries no board marker (built before signed manifests); it cannot be signed")
	}
	if bytes.Contains(image[i+1:], marker) {
		return 0, errors.New("this image carries more than one board marker")
	}
	id := binary.BigEndian.Uint32(image[i+len(marker):])
	if !knownBoardID(id) {
		return 0, fmt.Errorf("unknown board marker 0x%08x", id)
	}
	return id, nil
}

// SigningKey is the operator's Ed25519 key. The file is also the backup:
// exporting it and importing it on another Graywolf restores the same key.
type SigningKey struct {
	Format    string `json:"format"`
	KeyID     byte   `json:"key_id"`
	Seed      string `json:"seed"`
	PublicKey string `json:"public_key"`
	Created   string `json:"created"`
}

func (k SigningKey) private() (ed25519.PrivateKey, error) {
	seed, err := base64.RawURLEncoding.DecodeString(k.Seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid signing key seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (k SigningKey) validate() error {
	if k.Format != signingKeyFormat {
		return errors.New("not a Graywolf OTA signing key file")
	}
	priv, err := k.private()
	if err != nil {
		return err
	}
	if base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)) != k.PublicKey {
		return errors.New("signing key file is inconsistent: its public key does not match its seed")
	}
	return nil
}

// Fingerprint matches the one the iGate WebUI shows for an installed public key.
func (k SigningKey) Fingerprint() string { return keyFingerprint(k.PublicKey) }

func newSigningKey(id byte, now time.Time) (SigningKey, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return SigningKey{}, err
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return SigningKey{Format: signingKeyFormat, KeyID: id, Seed: base64.RawURLEncoding.EncodeToString(seed), PublicKey: base64.RawURLEncoding.EncodeToString(pub), Created: now.UTC().Format(time.RFC3339)}, nil
}

func parseSigningKey(b []byte) (SigningKey, error) {
	var k SigningKey
	if err := json.Unmarshal(b, &k); err != nil {
		return k, errors.New("not a Graywolf OTA signing key file")
	}
	return k, k.validate()
}

// SigningKeyInfo is what the WebUI shows; never the seed.
type SigningKeyInfo struct {
	Present     bool   `json:"present"`
	KeyID       byte   `json:"key_id,omitempty"`
	PublicKey   string `json:"public_key,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Created     string `json:"created,omitempty"`
}

func (s *Service) signingKeyPath() string { return filepath.Join(s.root, signingKeyFile) }

func (s *Service) signingKey() (SigningKey, bool, error) {
	b, err := os.ReadFile(s.signingKeyPath())
	if errors.Is(err, os.ErrNotExist) {
		return SigningKey{}, false, nil
	}
	if err != nil {
		return SigningKey{}, false, err
	}
	k, err := parseSigningKey(b)
	return k, err == nil, err
}

func (s *Service) SigningKeyInfo() (SigningKeyInfo, error) {
	k, ok, err := s.signingKey()
	if err != nil || !ok {
		return SigningKeyInfo{}, err
	}
	return SigningKeyInfo{Present: true, KeyID: k.KeyID, PublicKey: k.PublicKey, Fingerprint: k.Fingerprint(), Created: k.Created}, nil
}

// GenerateSigningKey never replaces an existing key: losing it would require
// visiting every station that trusts it. Replacement is remove, then create.
func (s *Service) GenerateSigningKey(id byte) (SigningKeyInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok, err := s.signingKey(); ok || err != nil {
		if err == nil {
			err = errors.New("a signing key already exists; export it before replacing it")
		}
		return SigningKeyInfo{}, err
	}
	if id == 0 {
		return SigningKeyInfo{}, errors.New("key id must be 1–255")
	}
	k, err := newSigningKey(id, time.Now())
	if err != nil {
		return SigningKeyInfo{}, err
	}
	if err = s.storeSigningKey(k); err != nil {
		return SigningKeyInfo{}, err
	}
	return SigningKeyInfo{Present: true, KeyID: k.KeyID, PublicKey: k.PublicKey, Fingerprint: k.Fingerprint(), Created: k.Created}, nil
}

// ExportSigningKey returns the backup file, seed included.
func (s *Service) ExportSigningKey() ([]byte, error) {
	k, ok, err := s.signingKey()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("no signing key")
	}
	return json.MarshalIndent(k, "", "  ")
}

// ImportSigningKey restores a backup. An existing different key is kept.
func (s *Service) ImportSigningKey(b []byte) (SigningKeyInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, err := parseSigningKey(b)
	if err != nil {
		return SigningKeyInfo{}, err
	}
	if old, ok, err := s.signingKey(); err != nil {
		return SigningKeyInfo{}, err
	} else if ok && (old.Seed != k.Seed || old.KeyID != k.KeyID) {
		return SigningKeyInfo{}, errors.New("a different signing key is installed; remove it first")
	}
	if err = s.storeSigningKey(k); err != nil {
		return SigningKeyInfo{}, err
	}
	return SigningKeyInfo{Present: true, KeyID: k.KeyID, PublicKey: k.PublicKey, Fingerprint: k.Fingerprint(), Created: k.Created}, nil
}

func (s *Service) RemoveSigningKey() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(s.signingKeyPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Service) storeSigningKey(k SigningKey) error {
	b, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(s.root, 0700); err != nil {
		return err
	}
	return write(s.signingKeyPath(), append(b, '\n'))
}

// signedManifest returns the manifest for this image. A manifest already
// issued for the same image, board, version and key is returned byte for
// byte, so an interrupted transfer resumes against the manifest the station
// kept; a new signature with a new issue time would not match it.
func (s *Service) signedManifest(image []byte, board uint32, version string, now time.Time) ([]byte, error) {
	k, ok, err := s.signingKey()
	if err != nil || !ok {
		return nil, err
	}
	priv, err := k.private()
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	m := Manifest{KeyID: k.KeyID, Board: board, Size: uint32(len(image)), SHA256: sha256Sum(image), Version: version}
	if _, err = m.unsigned(); err != nil {
		return nil, err
	}
	path := filepath.Join(s.root, signedManifestsFolder, fmt.Sprintf("%08x-%x.bin", board, m.SHA256))
	if old, err := os.ReadFile(path); err == nil {
		if prev, err := VerifyManifest(old, k.KeyID, pub); err == nil && !prev.Delta && prev.Version == version && prev.Board == board && prev.Size == m.Size && prev.SHA256 == m.SHA256 {
			return old, nil
		}
	}
	m.Issued = uint32(now.UTC().Unix())
	b, err := SignManifest(m, priv)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	return b, write(path, b)
}

// manifestStatusText explains the firmware statuses 6–12.
func manifestStatusText(status byte) string {
	switch status {
	case 6:
		return "the station rejected the manifest signature"
	case 7:
		return "the station does not hold this signing key (never installed or removed)"
	case 8:
		return "the station requires an operator-signed manifest"
	case 9:
		return "the transfer does not match the signed manifest (or the station holds a transfer signed with another manifest: abort it first)"
	case 10:
		return "the station does not accept this manifest (format or delta package)"
	case 11:
		return "the signed image is built for another board"
	case 12:
		return "the station does not run the base image of this patch: use the complete image"
	case 13:
		return "the station runs a newer version: tick \"Install an older version\" to go back"
	}
	return ""
}

func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

// The candidate was checked against its manifest before sending, so a mismatch
// (or BUSY) on a patch means that its storage already holds another transfer.
const patchStorageOccupied = "the patch storage of this station already holds another transfer: tick Discard the previous inactive candidate to replace it, or choose the other slot on an 8 MB board"

// manifestRefusal turns an engine error carrying a station's signed-manifest
// refusal (statuses 6-13) into the operator text; "" for other errors.
func manifestRefusal(err string) string {
	for status := byte(6); status <= 13; status++ {
		if text := manifestStatusText(status); strings.Contains(err, text) {
			return "The station refused the update: " + text + "."
		}
	}
	// STORAGE (3) on the manifest itself: the station's signing policy or
	// key slots cannot be read, which blocks every radio installation.
	if strings.HasPrefix(err, "signed manifest refused:") && strings.Contains(err, "status=3") {
		return "The station refused the update: it cannot read its signing settings (policy or key slot); check them on its WebUI or USB console."
	}
	if strings.HasPrefix(err, "the signed manifest does not describe") || strings.HasPrefix(err, "signed manifest:") {
		return err + "."
	}
	return ""
}
