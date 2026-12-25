//go:build otabench

package radioota

// Radio bench of patch reception (step 3 of the delta plan): GENATX (F4MLV-15,
// Heltec V3) runs OTA_BENCH_BASE and receives the patch to OTA_BENCH_IMAGE in
// depot slot 1. Nothing is activated. Run as root, Graywolf stopped or idle:
//
//	go test -c -tags otabench -o bench.test ./pkg/radioota
//	sudo OTA_BENCH_DIR=<dir> OTA_BENCH_BASE=<bin> OTA_BENCH_IMAGE=<bin> ./bench.test -test.run TestBenchDeltaTransfer -test.v

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/otadelta"
)

func TestBenchDeltaTransfer(t *testing.T) {
	dir := os.Getenv("OTA_BENCH_DIR")
	base, err := os.ReadFile(os.Getenv("OTA_BENCH_BASE"))
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(os.Getenv("OTA_BENCH_IMAGE"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	priv, err := signing.private()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := otadelta.Create(base, image)
	if err != nil {
		t.Fatal(err)
	}
	patch, err := otadelta.Pack(raw)
	if err != nil {
		t.Fatal(err)
	}
	const heltec = 0x484c5633
	sign := func(from []byte) []byte {
		m := Manifest{KeyID: signing.KeyID, Board: heltec, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true,
			BaseSHA256: sha256.Sum256(from), Issued: uint32(time.Now().Unix()), Version: "bench"}
		b, err := SignManifest(m, priv)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	manifest := sign(base)
	cfg, err := s.Settings("GENATX")
	if err != nil || cfg.Via != "" {
		t.Fatalf("unexpected settings: via=%q %v", cfg.Via, err)
	}
	store, err := configstore.Open(benchDB)
	if err != nil {
		t.Fatal(err)
	}
	key := credential(t, store, "GENATX", "F4MLV-15")
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	b := &bench{t: t, dir: dir, cfg: cfg, counter: filepath.Join(dir, "counter"), profiles: filepath.Join(dir, "profiles.json")}
	patchPath := filepath.Join(dir, "patch.bin")
	for path, data := range map[string][]byte{b.profiles: profiles, patchPath: patch} {
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("patch %d bytes, image %d", len(patch), len(image))
	con := openConsoleAt(t, dir, genatxConsole, "genatx-console.log")
	send := func(name string, manifest []byte, extra []string, tamper func(byte, []byte) (byte, []byte), onSend func(byte, uint32) error) (error, []string) {
		return b.runTo("F4MLV-15", key, con, name, image, manifest, heltec, append([]string{"--depot-slot", "0", "--delta-patch", patchPath}, extra...), tamper, onSend)
	}

	// 1. The station itself refuses a signed patch for another base, even
	// though the engine's own check passed on the genuine manifest.
	wrong := sign(image)
	err, st := send("1-wrong-base", manifest, []string{"--replace-existing"}, func(op byte, p []byte) (byte, []byte) {
		if op == opManifest {
			return op, bytes.Clone(wrong)
		}
		return op, nil
	}, nil)
	expect(t, "wrong base", err, "does not run the base image", st, "op=15 status=12")

	// 2. Interrupted after 10 pages, then resumed from the durable page.
	stop := errors.New("bench interruption")
	err, _ = send("2-interrupted", manifest, nil, nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset >= 10*4096 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatal("interruption:", err)
	}
	first := uint32(0xffffffff)
	err, st = send("3-resumed", manifest, nil, nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset < first {
			first = offset
		}
		return nil
	})
	if err != nil {
		t.Fatal("resume:", err)
	}
	expect(t, "resume", err, "", st, "op=18 status=0")
	if first != 10*4096 {
		t.Errorf("resumed at %d, want %d", first, 10*4096)
	}
	out, _ := os.ReadFile(filepath.Join(dir, "3-resumed", "engine.out"))
	if !strings.Contains(string(out), `"event":"delta_stored"`) {
		t.Error("no delta_stored event")
	}
}
