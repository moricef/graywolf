package radioota

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8032 section 7.1, test 1: the Go primitive the manifest relies on.
func TestEd25519RFC8032Vector(t *testing.T) {
	seed := mustHex(t, "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	key := ed25519.NewKeyFromSeed(seed)
	if got := hex.EncodeToString(key.Public().(ed25519.PublicKey)); got != "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a" {
		t.Fatalf("public key %s", got)
	}
	sig := "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b"
	if got := hex.EncodeToString(ed25519.Sign(key, nil)); got != sig {
		t.Fatalf("signature %s", got)
	}
}

// vectorManifest is the cross-check shared with the firmware host test
// (tools/lora_ota/testdata/signed_manifest_v1.txt in the iGate repository).
func vectorManifest(t *testing.T) (ed25519.PrivateKey, Manifest) {
	seed := bytes.Repeat([]byte{0x42}, 32)
	m := Manifest{KeyID: 7, Board: 0x484C5633, Size: 1806144, Issued: 1797163200, Version: "4.0.2RXT-OTA2.4"}
	for i := range m.SHA256 {
		m.SHA256[i] = byte(i)
	}
	return ed25519.NewKeyFromSeed(seed), m
}

func TestManifestVector(t *testing.T) {
	key, m := vectorManifest(t)
	b, err := SignManifest(m, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != manifestBytes {
		t.Fatalf("%d bytes", len(b))
	}
	text := "public_key " + hex.EncodeToString(key.Public().(ed25519.PublicKey)) + "\nmanifest " + hex.EncodeToString(b) + "\n"
	path := filepath.Join("testdata", "signed_manifest_v1.txt")
	if os.Getenv("GRAYWOLF_WRITE_VECTORS") == "1" {
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != text {
		t.Fatalf("vector changed:\n%s\nwant\n%s", text, want)
	}
}

func TestManifestSignVerify(t *testing.T) {
	key, m := vectorManifest(t)
	pub := key.Public().(ed25519.PublicKey)
	b, err := SignManifest(m, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyManifest(b, 7, pub)
	if err != nil || got != m {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = VerifyManifest(b, 8, pub); err == nil {
		t.Fatal("other key id accepted")
	}
	for _, i := range []int{1, 4, 8, 12, 76, 80, 103, 104, 167} {
		c := bytes.Clone(b)
		c[i] ^= 1
		if _, err := VerifyManifest(c, 7, pub); err == nil {
			t.Fatalf("byte %d altered and accepted", i)
		}
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32))
	if _, err = VerifyManifest(b, 7, other.Public().(ed25519.PublicKey)); err == nil {
		t.Fatal("wrong public key accepted")
	}
}

func TestManifestFieldRules(t *testing.T) {
	key, m := vectorManifest(t)
	for _, v := range []string{"", strings.Repeat("A", 25), "4.0.2\x01", "é"} {
		m.Version = v
		if _, err := SignManifest(m, key); err == nil {
			t.Fatalf("version %q accepted", v)
		}
	}
	m.Version = strings.Repeat("A", 24)
	b, err := SignManifest(m, key)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := ParseManifest(b); err != nil || p.Version != m.Version {
		t.Fatalf("%q %v", p.Version, err)
	}
	m.Version = "4.0.2"
	m.Board = 0x12345678
	if _, err = SignManifest(m, key); err == nil {
		t.Fatal("unknown board signed")
	}
	_, m = vectorManifest(t)
	b, _ = SignManifest(m, key)
	delta := bytes.Clone(b)
	delta[2] = 1
	if _, err = ParseManifest(delta); err == nil || !strings.Contains(err.Error(), "delta") {
		t.Fatalf("delta: %v", err)
	}
	padded := bytes.Clone(b)
	padded[103] = 'X' // byte after the NUL that ends "4.0.2RXT-OTA2.4"
	if _, err = ParseManifest(padded); err == nil {
		t.Fatal("bytes after the version NUL accepted")
	}
}

func TestImageBoardMarker(t *testing.T) {
	image := make([]byte, 4096)
	if _, err := ImageBoard(image); err == nil {
		t.Fatal("image without marker accepted")
	}
	put := func(at int, id uint32) {
		copy(image[at:], imageBoardMarker)
		binary.BigEndian.PutUint32(image[at+len(imageBoardMarker):], id)
	}
	put(1000, 0x51524C50)
	if id, err := ImageBoard(image); err != nil || id != 0x51524C50 {
		t.Fatalf("%08x %v", id, err)
	}
	put(3000, 0x484C5633)
	if _, err := ImageBoard(image); err == nil {
		t.Fatal("two markers accepted")
	}
	image = make([]byte, 4096)
	put(10, 0x01020304)
	if _, err := ImageBoard(image); err == nil {
		t.Fatal("unknown board accepted")
	}
}

func TestSigningKeyLifecycle(t *testing.T) {
	root := t.TempDir()
	s := New(root, nil)
	if info, err := s.SigningKeyInfo(); err != nil || info.Present {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := s.GenerateSigningKey(0); err == nil {
		t.Fatal("key id 0 accepted")
	}
	info, err := s.GenerateSigningKey(3)
	if err != nil || !info.Present || info.KeyID != 3 || len(info.Fingerprint) != 6 {
		t.Fatalf("%+v %v", info, err)
	}
	st, err := os.Stat(filepath.Join(root, signingKeyFile))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("key file mode %v %v", st.Mode(), err)
	}
	if _, err = s.GenerateSigningKey(4); err == nil {
		t.Fatal("existing key replaced")
	}
	backup, err := s.ExportSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	// Restore on another Graywolf: same key, same fingerprint.
	r := New(t.TempDir(), nil)
	restored, err := r.ImportSigningKey(backup)
	if err != nil || restored != info {
		t.Fatalf("%+v %v", restored, err)
	}
	if _, err = r.ImportSigningKey(backup); err != nil {
		t.Fatalf("re-import of the same key: %v", err)
	}
	other := New(t.TempDir(), nil)
	if _, err = other.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	if _, err = other.ImportSigningKey(backup); err == nil {
		t.Fatal("import replaced a different key")
	}
	tampered := bytes.Replace(backup, []byte(info.PublicKey), []byte(strings.Repeat("A", len(info.PublicKey))), 1)
	if _, err = New(t.TempDir(), nil).ImportSigningKey(tampered); err == nil {
		t.Fatal("inconsistent key file accepted")
	}
	if err = s.RemoveSigningKey(); err != nil {
		t.Fatal(err)
	}
	if info, _ := s.SigningKeyInfo(); info.Present {
		t.Fatal("key still present after removal")
	}
}

func TestSignedManifestReusedForResume(t *testing.T) {
	s := New(t.TempDir(), nil)
	image := bytes.Repeat([]byte{0xa5}, 5000)
	if b, err := s.signedManifest(image, 0x54474732, "4.0.2", time.Unix(1000, 0)); err != nil || b != nil {
		t.Fatalf("without a key: %x %v", b, err)
	}
	if _, err := s.GenerateSigningKey(1); err != nil {
		t.Fatal(err)
	}
	first, err := s.signedManifest(image, 0x54474732, "4.0.2", time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.signedManifest(image, 0x54474732, "4.0.2", time.Unix(9000, 0))
	if err != nil || !bytes.Equal(first, again) {
		t.Fatalf("resume did not reuse the manifest: %v", err)
	}
	changed, err := s.signedManifest(image, 0x54474732, "4.0.3", time.Unix(9000, 0))
	if err != nil || bytes.Equal(first, changed) {
		t.Fatalf("new version reused the old manifest: %v", err)
	}
	if _, err = s.signedManifest(image, 0x54474732, strings.Repeat("9", 25), time.Unix(9000, 0)); err == nil {
		t.Fatal("25-character version signed")
	}
	// A new key invalidates the stored manifest instead of reusing it.
	if err = s.RemoveSigningKey(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.GenerateSigningKey(2); err != nil {
		t.Fatal(err)
	}
	rotated, err := s.signedManifest(image, 0x54474732, "4.0.3", time.Unix(9000, 0))
	if err != nil || rotated[1] != 2 {
		t.Fatalf("rotated key: %v", err)
	}
}

func TestManifestRefusalReachesTheJob(t *testing.T) {
	root := t.TempDir()
	svc := New(root, nil)
	line := `{"event":"engine_failed","error":"OTA operation 19 rejected: the station does not hold this signing key (never installed or removed) (status=7)"}`
	j := &Job{State: "running", dir: root}
	svc.run(j, func(args []string, out io.Writer) error {
		fmt.Fprintln(out, line)
		return errors.New("failed")
	}, nil)
	if j.State != "failed" || j.Error != "The station refused the update: the station does not hold this signing key (never installed or removed)." {
		t.Fatalf("%+v", j.Error)
	}
	if got := manifestRefusal("signed manifest refused: OTA operation 43 rejected: status=3 offset=0"); !strings.Contains(got, "cannot read its signing settings") {
		t.Fatal(got)
	}
	if manifestRefusal("radio response timeout") != "" {
		t.Fatal("unrelated error taken as a manifest refusal")
	}
}
