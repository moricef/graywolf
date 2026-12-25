package radioota

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/otadelta"
)

func deltaService(t *testing.T, model string) *Service {
	t.Helper()
	s := New(t.TempDir(), nil)
	p := Profile{Frequency: 433775000, Bandwidth: 125000, SF: 12, CR: 5, Power: 2}
	if err := s.Save("DEMO", Settings{TargetBoard: model, Bridge: "SIMULATED-NO-RADIO", Normal: p, Transfer: p}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateDeltaFromLastRunningImage(t *testing.T) {
	base := preparedFake(0x54474732, "").image
	image := bytes.Clone(base)
	copy(image[256:], imageBoardMarker+"TGG2")
	sum := sha256.Sum256(base)
	s := deltaService(t, "ttgo-lora32-v21")
	if _, err := s.CreateDelta("DEMO", "", "new", image); !errors.Is(err, ErrUnknownBase) {
		t.Fatalf("unknown running image: %v", err)
	}
	// An earlier transfer sent the base; the last attempt read it back.
	dir := filepath.Join(s.root, "transfers", "old")
	pending := false
	j := &Job{Target: "DEMO", State: "succeeded", SHA256: hex.EncodeToString(sum[:]), dir: dir, Final: &BootProof{Pending: &pending, Running: 1, Boot: 1, ImageSHA: hex.EncodeToString(sum[:])}}
	if err := s.persist(j); err != nil {
		t.Fatal(err)
	}
	s.jobs["DEMO"] = j
	if _, err := s.CreateDelta("DEMO", "", "new", image); !errors.Is(err, ErrUnknownBase) {
		t.Fatalf("missing base file: %v", err)
	}
	if err := write(filepath.Join(dir, "firmware.bin"), base); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDelta("DEMO", "", "new", image); err == nil {
		t.Fatal("created without a signing key")
	}
	if _, err := s.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	d, err := s.CreateDelta("DEMO", "", "new", image)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Fits || !d.NeedsP2 || d.Room != 229376 || d.ImageSize != len(image) || d.BaseSHA256 != j.SHA256 {
		t.Fatalf("%+v", d)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(d.Manifest)
	m, err := s.checkDeltaManifest(raw, image, 0x54474732, "new")
	if err != nil || m.BaseSHA256 != sum {
		t.Fatalf("manifest: %v", err)
	}
	container, err := os.ReadFile(s.deltaPath(m.Board, m.BaseSHA256, m.SHA256, "patch"))
	if err != nil || len(container) != d.PatchSize {
		t.Fatalf("patch not kept: %v", err)
	}
	patch, _ := otadelta.Unpack(container)
	if got, err := otadelta.Apply(base, patch); err != nil || !bytes.Equal(got, image) {
		t.Fatalf("kept patch: %v", err)
	}
	// The manifest already issued is kept; another version gets its own.
	later, err := s.signedDeltaManifest(base, image, m.Board, "new", time.Now().Add(time.Hour))
	if err != nil || !bytes.Equal(later, raw) {
		t.Fatalf("manifest reissued: %v", err)
	}
	if other, err := s.signedDeltaManifest(base, image, m.Board, "other", time.Now()); err != nil || bytes.Equal(other, raw) {
		t.Fatalf("version ignored: %v", err)
	}
	if _, err = s.CreateDelta("DEMO", "", "new", base); err == nil {
		t.Fatal("image without board marker accepted")
	}
	pending = true
	if j.runningImage() != "" {
		t.Fatal("unconfirmed image used as base")
	}
}

func TestDeltaBaseFileAndRoom(t *testing.T) {
	image := preparedFake(0x484c5633, "").image
	copy(image[256:], imageBoardMarker+"HLV3")
	s := deltaService(t, "heltec-v3")
	if _, err := s.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	other := bytes.Clone(image)
	copy(other[256:], imageBoardMarker+"QRLP")
	if _, err := s.AddDeltaBase("DEMO", other); err == nil {
		t.Fatal("base for another board accepted")
	}
	base := bytes.Clone(image)
	base[4000] ^= 1
	sum, err := s.AddDeltaBase("DEMO", base)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.CreateDelta("DEMO", sum, "new", image)
	if err != nil || !d.Fits || d.NeedsP2 || d.Room != 1966080 {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err = s.CreateDelta("DEMO", d.SHA256, "new", image); !errors.Is(err, ErrUnknownBase) {
		t.Fatalf("base not held: %v", err)
	}
	if err = os.WriteFile(filepath.Join(s.root, basesFolder, sum+".bin"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateDelta("DEMO", sum, "new", image); !errors.Is(err, ErrUnknownBase) {
		t.Fatalf("damaged base used: %v", err)
	}
	if b, _ := json.Marshal(d); bytes.Contains(b, []byte("seed")) {
		t.Fatal("secret exposed")
	}
}

func TestDeltaTooLargeForTheBoard(t *testing.T) {
	s := deltaService(t, "ttgo-lora32-v21")
	if _, err := s.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	// Incompressible images sharing nothing but their header.
	fill := func(seed byte) []byte {
		b := bytes.Clone(preparedFake(0x54474732, "").image)
		h := sha256.Sum256([]byte{seed})
		for len(b) < 300000 {
			b = append(b, h[:]...)
			h = sha256.Sum256(h[:])
		}
		copy(b[256:], imageBoardMarker+"TGG2")
		return b
	}
	base := fill(1)
	sum, err := s.AddDeltaBase("DEMO", base)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.CreateDelta("DEMO", sum, "new", fill(2))
	if err != nil || d.Fits || d.PatchSize <= d.Room {
		t.Fatalf("%+v %v", d, err)
	}
}
