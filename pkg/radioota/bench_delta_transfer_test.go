//go:build otabench

package radioota

// Radio bench of the delta update (steps 3 to 5 of the plan): GENATX (F4MLV-15,
// Heltec V3) runs OTA_BENCH_BASE and receives the patch to OTA_BENCH_IMAGE in
// depot slot 1. Run as root, Graywolf stopped or idle:
//
//	go test -c -tags otabench -o bench.test ./pkg/radioota
//	sudo OTA_BENCH_DIR=<dir> OTA_BENCH_BASE=<bin> OTA_BENCH_IMAGE=<bin> ./bench.test -test.run TestBenchDeltaTransfer -test.v

import (
	"bytes"
	"context"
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
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

type deltaBench struct {
	*bench
	con                *console
	key, image, patch  []byte
	manifest, wrong    []byte
	patchPath, version string
}

func newDeltaBench(t *testing.T) *deltaBench {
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
	return &deltaBench{bench: b, con: con, key: key, image: image, patch: patch, manifest: manifest, wrong: sign(image), patchPath: patchPath, version: os.Getenv("OTA_BENCH_VERSION")}
}

func (d *deltaBench) send(name string, extra []string, tamper func(byte, []byte) (byte, []byte), onSend func(byte, uint32) error) (error, []string) {
	args := append([]string{"--depot-slot", "0", "--delta-patch", d.patchPath, "--expected-version", d.version}, extra...)
	return d.runTo("F4MLV-15", d.key, d.con, name, d.image, d.manifest, 0x484c5633, args, tamper, onSend)
}

func (d *deltaBench) events(name string) string {
	out, _ := os.ReadFile(filepath.Join(d.dir, name, "engine.out"))
	return string(out)
}

func TestBenchDeltaTransfer(t *testing.T) {
	d := newDeltaBench(t)
	stop := errors.New("bench interruption")
	beforeApply := func(op byte, _ uint32) error {
		if op == opDeltaApply {
			return stop
		}
		return nil
	}

	// 1. The station itself refuses a signed patch for another base, even
	// though the engine's own check passed on the genuine manifest.
	err, st := d.send("1-wrong-base", []string{"--replace-existing"}, func(op byte, p []byte) (byte, []byte) {
		if op == opManifest {
			return op, bytes.Clone(d.wrong)
		}
		return op, nil
	}, nil)
	expect(t, "wrong base", err, "does not run the base image", st, "op=15 status=12")

	// 2. Interrupted after 10 pages, then resumed from the durable page.
	err, _ = d.send("2-interrupted", nil, nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset >= 10*4096 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatal("interruption:", err)
	}
	first := uint32(0xffffffff)
	err, st = d.send("3-resumed", nil, nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset < first {
			first = offset
		}
		return beforeApply(op, offset)
	})
	if !errors.Is(err, stop) {
		t.Fatal("resume:", err)
	}
	expect(t, "resume", err, "", st, "op=18 status=0")
	if first != 10*4096 {
		t.Errorf("resumed at %d, want %d", first, 10*4096)
	}
	if !strings.Contains(d.events("3-resumed"), `"event":"delta_stored"`) {
		t.Error("no delta_stored event")
	}
}

// TestBenchDeltaApply: step 4. Installs OTA_BENCH_IMAGE, whose version is
// OTA_BENCH_VERSION, on the station that runs OTA_BENCH_BASE.
func TestBenchDeltaApply(t *testing.T) {
	d := newDeltaBench(t)

	// 1. One altered patch byte: rebuilt, refused by the station, not activated.
	bad := bytes.Clone(d.patch)
	bad[len(bad)*3/4] ^= 0x10
	if err := os.WriteFile(d.patchPath, bad, 0600); err != nil {
		t.Fatal(err)
	}
	err, st := d.send("1-altered", []string{"--replace-existing"}, nil, nil)
	expect(t, "altered", err, "could not rebuild the signed image", st, "op=45 status=4")
	for _, s := range st {
		if strings.HasPrefix(s, "op=19 ") {
			t.Fatal("altered patch activated")
		}
	}
	if err = os.WriteFile(d.patchPath, d.patch, 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Reset while the image is being rebuilt: the running image starts again.
	stop := errors.New("bench reset")
	asked, mark := 0, 0
	err, _ = d.send("2-reset", []string{"--replace-existing"}, nil, func(op byte, _ uint32) error {
		if op != opDeltaApply {
			return nil
		}
		if asked++; asked < 4 {
			return nil
		}
		mark = d.con.mark()
		_ = d.con.port.SetRTS(true)
		time.Sleep(100 * time.Millisecond)
		_ = d.con.port.SetRTS(false)
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal("reset:", err)
	}
	ready := ""
	for _, l := range d.con.since(mark) {
		if strings.HasPrefix(l, "[RFOTA] Ready") {
			ready = l
		}
	}
	if !strings.Contains(ready, "running=app0 pending=0") {
		t.Fatalf("after the reset: %q", ready)
	}

	// 3. Same patch, no block sent again; then rollback, reactivation, confirmation.
	blocks := 0
	err, _ = d.send("3-installed", []string{"--exercise-confirm-timeout"}, nil, func(op byte, _ uint32) error {
		if op == opWindowData {
			blocks++
		}
		return nil
	})
	if err != nil {
		t.Fatal("install:", err)
	}
	if blocks != 0 {
		t.Errorf("%d blocks sent again", blocks)
	}
	for _, event := range []string{"delta_applied", "confirmation_timeout_rollback", "radio_confirmed", "post_install_verified"} {
		if !strings.Contains(d.events("3-installed"), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
}

// TestBenchDeltaRelay: step 5. BALEST (F4MLV-16, TTGO with table P2) runs
// OTA_BENCH_BASE from app0 and stores the patch in its delta0 partition; every
// frame goes through GENATX (F4MLV-15).
func TestBenchDeltaRelay(t *testing.T) {
	dir, version := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_VERSION")
	read := func(name string) []byte {
		b, err := os.ReadFile(os.Getenv(name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, image := read("OTA_BENCH_BASE"), read("OTA_BENCH_IMAGE")
	const ttgo = 0x54474732
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no signing key", err)
	}
	priv, err := signing.private()
	must(err)
	raw, err := otadelta.Create(base, image)
	must(err)
	patch, err := otadelta.Pack(raw)
	must(err)
	manifest, err := SignManifest(Manifest{KeyID: signing.KeyID, Board: ttgo, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Delta: true,
		BaseSHA256: sha256.Sum256(base), Issued: uint32(time.Now().Unix()), Version: version}, priv)
	must(err)
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.Via != "F4MLV-15" || cfg.RelayRecipient != "GENATX" || len(cfg.Chain) != 0 {
		t.Fatalf("unexpected route: via=%q relay=%q %v", cfg.Via, cfg.RelayRecipient, err)
	}
	secret, err := s.RevealRouteKey(benchTarget)
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	commands := remoteactions.NewCommandCredentialStore(store.DB())
	profiles, _ := json.Marshal(struct {
		Normal   Profile `json:"normal"`
		Transfer Profile `json:"transfer"`
	}{cfg.Normal, cfg.Transfer})
	key := credential(t, store, benchTarget, benchSigned)
	b := &bench{t: t, dir: dir, cfg: cfg, key: key, counter: filepath.Join(dir, "counter"), profiles: filepath.Join(dir, "profiles.json")}
	patchPath, routePath := filepath.Join(dir, "patch.bin"), filepath.Join(dir, "route.key")
	must(os.WriteFile(b.profiles, profiles, 0600))
	must(os.WriteFile(patchPath, patch, 0600))
	must(os.WriteFile(routePath, []byte(secret), 0600))
	b.signer = func(rf, signed, controller, command string) (string, uint64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return commands.ReserveEnvelope(ctx, rf, controller, command)
	}
	t.Logf("patch %d bytes, image %d", len(patch), len(image))
	b.console = openConsole(t, dir)
	genatx := openConsoleAt(t, dir, genatxConsole, "genatx-console.log")
	reset := func(c *console) {
		_ = c.port.SetRTS(true)
		time.Sleep(100 * time.Millisecond)
		_ = c.port.SetRTS(false)
	}
	extra := []string{"--depot-slot", "0", "--delta-patch", patchPath, "--expected-version", version, "--via", cfg.Via, "--route-key-file", routePath,
		"--prepare-route", "--recipient", benchTarget, "--relay-recipient", cfg.RelayRecipient}
	events := func(name string) string {
		out, _ := os.ReadFile(filepath.Join(dir, name, "engine.out"))
		return string(out)
	}

	// 1. The relay restarts during the transfer: the engine recovers by itself.
	// Then the target restarts while it rebuilds the image.
	stop := errors.New("bench reset")
	lost, asked, mark := false, 0, 0
	err, _ = b.run("1-link-lost", image, manifest, ttgo, append([]string{"--replace-existing"}, extra...), nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset >= 10*4096 && !lost {
			lost = true
			reset(genatx)
		}
		if op == opDeltaApply {
			if asked++; asked == 3 {
				mark = b.console.mark()
				reset(b.console)
				return stop
			}
		}
		return nil
	})
	if !errors.Is(err, stop) || !lost {
		t.Fatal("transfer:", err)
	}
	for _, event := range []string{"link_lost", "delta_stored"} {
		if !strings.Contains(events("1-link-lost"), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
	ready := ""
	for end := time.Now().Add(40 * time.Second); ready == "" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		for _, l := range b.console.since(mark) {
			if strings.HasPrefix(l, "[RFOTA] Ready") {
				ready = l
			}
		}
	}
	if !strings.Contains(ready, "running=app0 pending=0") {
		t.Fatalf("after the reset: %q", ready)
	}

	// 2. Same patch, no block sent again; rollback, reactivation, confirmation.
	blocks := 0
	err, _ = b.run("2-installed", image, manifest, ttgo, append([]string{"--exercise-confirm-timeout"}, extra...), nil, func(op byte, _ uint32) error {
		if op == opWindowData {
			blocks++
		}
		return nil
	})
	if err != nil {
		t.Fatal("install:", err)
	}
	if blocks != 0 {
		t.Errorf("%d blocks sent again", blocks)
	}
	for _, event := range []string{"delta_applied", "confirmation_timeout_rollback", "radio_confirmed", "post_install_verified"} {
		if !strings.Contains(events("2-installed"), `"event":"`+event+`"`) {
			t.Error("missing event", event)
		}
	}
}
