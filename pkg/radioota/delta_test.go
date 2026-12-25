package radioota

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func deltaForTest(t *testing.T, image []byte, board uint32, base [32]byte) (*Service, []byte, *Manifest) {
	t.Helper()
	s := New(t.TempDir(), nil)
	k, err := newSigningKey(7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.storeSigningKey(k); err != nil {
		t.Fatal(err)
	}
	priv, err := k.private()
	if err != nil {
		t.Fatal(err)
	}
	m := Manifest{KeyID: 7, Board: board, Version: "new", Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true, BaseSHA256: base}
	raw, err := SignManifest(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := s.checkDeltaManifest(raw, image, board, m.Version)
	if err != nil || *verified != m || raw[2] != 1 || !bytes.Equal(raw[44:76], base[:]) {
		t.Fatalf("delta round trip: %v", err)
	}
	return s, raw, verified
}

func TestDeltaSignatureAndCandidateBinding(t *testing.T) {
	p := preparedFake(0x54474732, "")
	copy(p.image[256:], imageBoardMarker+"TGG2")
	s, raw, m := deltaForTest(t, p.image, p.board, sha256.Sum256([]byte("base")))
	for _, i := range []int{1, 2, 3, 44, 75, 104, 167} {
		altered := bytes.Clone(raw)
		altered[i] ^= 1
		if _, err := s.checkDeltaManifest(altered, p.image, p.board, "new"); err == nil {
			t.Errorf("accepted changed byte %d", i)
		}
	}
	if _, err := s.checkDeltaManifest(raw, p.image, p.board, "other"); err == nil {
		t.Fatal("different version accepted")
	}
	if _, err := s.checkDeltaManifest(raw, p.image, 0x484c5633, "new"); err == nil {
		t.Fatal("different board accepted")
	}
	other := bytes.Clone(p.image)
	other[500] ^= 1
	if _, err := s.checkDeltaManifest(raw, other, p.board, "new"); err == nil {
		t.Fatal("different image accepted")
	}
	if _, err := New(t.TempDir(), nil).checkDeltaManifest(raw, p.image, p.board, "new"); err == nil {
		t.Fatal("missing key accepted")
	}
	m.Delta = false
	if _, err := m.unsigned(); err == nil {
		t.Fatal("base on a complete manifest")
	}
	m.Delta = true
	m.BaseSHA256 = [32]byte{}
	if _, err := m.unsigned(); err == nil {
		t.Fatal("zero base accepted")
	}
	path := filepath.Join(t.TempDir(), "manifest.bin")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	err := runNative(append(p.args(t, false), "--manifest", path), &bytes.Buffer{}, func(string) (otaPort, error) { t.Fatal("opened USB for delta transfer"); return nil, nil }, p.clock)
	if err == nil || !strings.Contains(err.Error(), "goes with its patch") {
		t.Fatalf("transfer: %v", err)
	}
}

func TestDeltaBaseRequiresFreshStableProof(t *testing.T) {
	m := Manifest{Delta: true, BaseSHA256: sha256.Sum256([]byte("base"))}
	pending := false
	p := BootProof{Pending: &pending, Running: 1, Boot: 1}
	for _, digest := range []string{"", "ZZ", strings.Repeat("0", 64), strings.Repeat("a", 64), strings.Repeat("f", 62)} {
		p.ImageSHA = digest
		if m.checkRunningBase(&p) == nil {
			t.Fatal("accepted", digest)
		}
	}
	p.ImageSHA = hex.EncodeToString(m.BaseSHA256[:])
	if err := m.checkRunningBase(&p); err != nil {
		t.Fatal(err)
	}
	pending = true
	if m.checkRunningBase(&p) == nil {
		t.Fatal("pending accepted")
	}
	pending = false
	p.Boot = 2
	if m.checkRunningBase(&p) == nil || m.checkRunningBase(nil) == nil {
		t.Fatal("unstable or missing proof accepted")
	}
}

func TestDeltaPreparationOverRelay(t *testing.T) {
	for _, match := range []bool{false, true} {
		p := preparedFake(0x54474732, "F4MLV-10")
		copy(p.image[256:], imageBoardMarker+"TGG2")
		p.committed = 4096
		p.received = bytes.Clone(p.image[:4096])
		p.sha = sha256.Sum256([]byte("running"))
		base := p.sha
		if !match {
			base[31] ^= 1
		}
		_, _, m := deltaForTest(t, p.image, p.board, base)
		var out bytes.Buffer
		err := runNative(p.args(t, true), &out, func(string) (otaPort, error) { return p, nil }, p.clock, preparationConfig{Signer: p.sign, delta: m})
		if (err == nil) != match || (!match && !strings.Contains(err.Error(), "delta base mismatch")) {
			t.Fatalf("match=%t err=%v", match, err)
		}
		if strings.Contains(out.String(), "preflight_verified") != match || strings.Contains(out.String(), "delta_base_verified") != match || !strings.Contains(out.String(), "preflight_session_released") {
			t.Fatalf("unexpected proof / release, match=%t", match)
		}
		if p.committed != 4096 || len(p.dataOffsets) != 0 || p.manifestCount != 0 {
			t.Fatal("preflight changed checkpoint")
		}
		for _, op := range p.ops {
			if op == opAbort || op == 11 || (op >= 15 && op != opDepotStatus) {
				t.Fatalf("unexpected operation %d", op)
			}
		}
	}
}
