package radioota

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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

func TestStartSendsTheCreatedPatch(t *testing.T) {
	base := preparedFake(0x484c5633, "").image
	image := bytes.Clone(base)
	copy(image[256:], imageBoardMarker+"HLV3")
	s := deltaService(t, "heltec-v3")
	if _, err := s.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	baseSHA, err := s.AddDeltaBase("DEMO", base)
	if err != nil {
		t.Fatal(err)
	}
	secret := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	opts := Options{ExpectedVersion: "new", PrepareRoute: true, DeltaBase: baseSHA}
	if _, err = s.Start("DEMO", "CTRL-1", "DEMO-1", secret, image, opts); err == nil || !strings.Contains(err.Error(), "create the patch") {
		t.Fatal("started without a patch:", err)
	}
	d, err := s.CreateDelta("DEMO", baseSHA, "new", image)
	if err != nil {
		t.Fatal(err)
	}
	wrong := opts
	wrong.ExpectedVersion = "other"
	if _, err = s.Start("DEMO", "CTRL-1", "DEMO-1", secret, image, wrong); err == nil {
		t.Fatal("patch signed for another version accepted")
	}
	args, applying := make(chan []string, 1), make(chan struct{})
	sum := sha256.Sum256(image)
	proof := func(running uint32, sha string) string {
		return fmt.Sprintf(`{"pending":%t,"running":%d,"boot":%d,"version":"new","image_sha":"%s"}`, false, running, running, sha)
	}
	s.runner = func(a []string, out io.Writer) error {
		args <- a
		fmt.Fprintf(out, `{"event":"route_authenticated","reply":%s}`+"\n", proof(65536, baseSHA))
		fmt.Fprintf(out, `{"event":"page_committed","written":%d}`+"\n", d.PatchSize)
		fmt.Fprintln(out, `{"event":"delta_stored"}`)
		fmt.Fprintf(out, `{"event":"delta_progress","written":%d}`+"\n", len(image)/2)
		<-applying
		pending := strings.Replace(proof(0x1f0000, hex.EncodeToString(sum[:])), "false", "true", 1)
		fmt.Fprintf(out, `{"event":"boot_pending_confirmation","reply":%s}`+"\n", pending)
		for _, event := range []string{"radio_confirmed", "post_install_verified"} {
			fmt.Fprintf(out, `{"event":"%s","reply":%s}`+"\n", event, proof(0x1f0000, hex.EncodeToString(sum[:])))
		}
		return nil
	}
	j, err := s.Start("DEMO", "CTRL-1", "DEMO-1", secret, image, opts)
	if err != nil {
		t.Fatal(err)
	}
	if j.Total != d.PatchSize || j.PatchSize != d.PatchSize || j.DeltaBaseSHA256 != baseSHA || j.SignedKeyID != 3 {
		t.Fatalf("%+v", j)
	}
	joined := strings.Join(<-args, " ")
	for _, want := range []string{"--delta-patch ", "--manifest ", "--depot-slot 0"} {
		if !strings.Contains(joined, want) {
			t.Fatal("missing", want, joined)
		}
	}
	wait := func(done func(*Job) bool) *Job {
		t.Helper()
		for i := 0; i < 500; i++ {
			if j := s.Status("DEMO"); done(j) {
				return j
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%+v", s.Status("DEMO"))
		return nil
	}
	if j = wait(func(j *Job) bool { return j.Phase == "applying" }); j.Written != j.Total {
		t.Fatalf("progress counts image bytes: %+v", j)
	}
	close(applying)
	if j = wait(func(j *Job) bool { return j.State != "running" }); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	// The installed image is known: the next patch needs no file.
	if j.runningImage() != hex.EncodeToString(sum[:]) {
		t.Fatal("installed image not recorded")
	}
	if _, err = s.findImage(j.runningImage()); err != nil {
		t.Fatal(err)
	}
}

func TestDeltaOptions(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	for name, o := range map[string]Options{
		"bad sha":       {DeltaBase: "ab"},
		"preflight":     {DeltaBase: sha, PreflightOnly: true},
		"unsigned":      {DeltaBase: sha, Unsigned: true},
		"depot":         {DeltaBase: sha, DepotSlot: 1},
		"served":        {DeltaBase: sha, ServeFrom: "RELAYX"},
		"slot 3":        {DeltaBase: sha, DeltaSlot: 3},
		"slot, no base": {DeltaSlot: 1},
	} {
		o.ExpectedVersion = "new"
		if o.Validate() == nil {
			t.Error(name)
		}
	}
	if err := (Options{ExpectedVersion: "new", DeltaBase: sha, DeltaSlot: 2, ReplaceExisting: true}).Validate(); err != nil {
		t.Error(err)
	}
}
