//go:build otabench

package radioota

// Radio bench of the operator-signed manifest (14 December 2026): refusals
// checked by a real station, not only by Graywolf. Controller F4MLV-2 over
// its USB bridge, target BALEST (F4MLV-16, TTGO) in direct range. Small
// images of a few pages: the station checks the manifest and the SHA-256
// without a full firmware transfer. Built only with -tags otabench; runs as
// root because it reads Graywolf's key files and database:
//
//	go test -c -tags otabench -o bench.test ./pkg/radioota
//	sudo OTA_BENCH_DIR=<dir> ./bench.test -test.run TestBenchSignedManifest -test.v -test.timeout 2h
//
// The proxy port rewrites chosen commands and recomputes their HMAC, as a
// controller holding the command key could; the signature must still stop it.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.bug.st/serial"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

const (
	benchRoot    = "/var/lib/graywolf/radio-ota"
	benchDB      = "/var/lib/graywolf/graywolf.db"
	benchTarget  = "BALEST"
	benchSigned  = "F4MLV-16"
	benchSource  = "F4MLV-2"
	benchConsole = "/dev/serial/by-id/usb-1a86_USB_Single_Serial_58EF073931-if00"
)

// console keeps BALEST's USB port open for the whole bench: opening it
// resets the board. Every line is logged; commands wait for their answer.
type console struct {
	port  serial.Port
	mu    sync.Mutex
	lines []string
	log   *os.File
}

func openConsole(t *testing.T, dir string) *console {
	return openConsoleAt(t, dir, benchConsole, "balest-console.log")
}

func openConsoleAt(t *testing.T, dir, path, name string) *console {
	p, err := serial.Open(path, &serial.Mode{BaudRate: 115200, InitialStatusBits: &serial.ModemOutputBits{RTS: false, DTR: false}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	c := &console{port: p, log: f}
	go func() {
		r := bufio.NewReader(p)
		for {
			line, err := r.ReadString('\n')
			if line != "" {
				line = strings.TrimRight(line, "\r\n")
				c.mu.Lock()
				c.lines = append(c.lines, line)
				fmt.Fprintf(c.log, "%s %s\n", time.Now().UTC().Format("15:04:05.000"), line)
				c.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	// Opening the port may reset the board: then wait for the OTA module.
	time.Sleep(3 * time.Second)
	for _, l := range c.since(0) {
		if strings.Contains(l, "rst:") {
			if _, err := c.wait("[RFOTA] Ready", 40*time.Second); err != nil {
				t.Fatal("BALEST did not boot:", err)
			}
			break
		}
	}
	return c
}

func (c *console) mark() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.lines) }

func (c *console) since(n int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.lines[n:]...)
}

func (c *console) wait(prefix string, timeout time.Duration) (string, error) {
	start, deadline := 0, time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, l := range c.since(start) {
			if strings.HasPrefix(l, prefix) {
				return l, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", fmt.Errorf("no %q", prefix)
}

func (c *console) command(t *testing.T, cmd, prefix string) string {
	n := c.mark()
	if _, err := c.port.Write([]byte(cmd + "\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range c.since(n) {
			if strings.HasPrefix(l, prefix) {
				return l
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s: no %s answer", cmd, prefix)
	return ""
}

// statuses returns "op=X status=Y" of the station's command log since n.
func (c *console) statuses(n int) []string {
	var out []string
	for _, l := range c.since(n) {
		if i := strings.Index(l, "op="); strings.HasPrefix(l, "[RFOTA] op=") && i >= 0 {
			f := strings.Fields(l[i:])
			if len(f) >= 2 {
				out = append(out, f[0]+" "+f[1])
			}
		}
	}
	return out
}

// proxy sits between the engine and the controller's USB bridge.
type proxy struct {
	otaPort
	key []byte
	// tamper returns a new op and payload, or nil to send the frame as is.
	tamper  func(op byte, payload []byte) (byte, []byte)
	onSend  func(op byte, offset uint32) error
	journal *os.File
}

func (p *proxy) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	if !strings.HasPrefix(line, "TX ") {
		return p.otaPort.Write(b)
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(line, "TX "))
	if err != nil {
		return p.otaPort.Write(b)
	}
	// Frame for a relay: watch the inner command. It is not rewritten, since
	// the envelope has its own key.
	routed := len(raw) >= 80 && bytes.Equal(raw[:4], []byte{0x3c, 0xff, 0x7d, 1})
	if routed {
		raw = raw[13 : len(raw)-16]
	}
	if len(raw) < 51 || !bytes.Equal(raw[:4], otaPrefix) {
		return p.otaPort.Write(b)
	}
	op, offset := raw[4], binary.BigEndian.Uint32(raw[13:17])
	if p.onSend != nil {
		if err := p.onSend(op, offset); err != nil {
			return 0, err
		}
	}
	if p.tamper != nil && !routed {
		payload := raw[35 : len(raw)-16]
		if newOp, changed := p.tamper(op, append([]byte{}, payload...)); changed != nil {
			frame := append(append([]byte{}, raw[:35]...), changed...)
			frame[4] = newOp
			binary.BigEndian.PutUint16(frame[17:19], uint16(len(changed)))
			frame = append(frame, tag(p.key, "LORA-APRS-OTA2", frame)...)
			fmt.Fprintf(p.journal, "%s tampered op %d -> op %d, %d payload bytes\n", time.Now().UTC().Format("15:04:05.000"), op, frame[4], len(changed))
			if _, err := p.otaPort.Write([]byte("TX " + hex.EncodeToString(frame) + "\n")); err != nil {
				return 0, err
			}
			return len(b), nil
		}
	}
	return p.otaPort.Write(b)
}

type bench struct {
	t        *testing.T
	dir      string
	cfg      Settings
	key      []byte // command key of BALEST
	signing  SigningKey
	priv     ed25519.PrivateKey
	console  *console
	counter  string
	profiles string
	sessions int
	signer   CommandSigner // for --prepare-route
}

func (b *bench) image(seed int64, pages int) []byte {
	img := make([]byte, pages*4096+100)
	rand.New(rand.NewSource(seed)).Read(img)
	return img
}

func (b *bench) manifest(img []byte, board uint32, issued uint32, priv ed25519.PrivateKey, keyID byte) []byte {
	m := Manifest{KeyID: keyID, Board: board, Size: uint32(len(img)), SHA256: sha256.Sum256(img), Issued: issued, Version: "bench"}
	signed, err := SignManifest(m, priv)
	if err != nil {
		b.t.Fatal(err)
	}
	return signed
}

// run starts one engine session; it returns the engine error and the
// station's "op=X status=Y" log for that session.
func (b *bench) run(name string, img, manifest []byte, board uint32, extra []string, tamper func(byte, []byte) (byte, []byte), onSend func(byte, uint32) error) (error, []string) {
	return b.runTo(benchSigned, b.key, b.console, name, img, manifest, board, extra, tamper, onSend)
}

func (b *bench) runTo(signed string, key []byte, con *console, name string, img, manifest []byte, board uint32, extra []string, tamper func(byte, []byte) (byte, []byte), onSend func(byte, uint32) error) (error, []string) {
	dir := filepath.Join(b.dir, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.t.Fatal(err)
	}
	write := func(n string, d []byte) string {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, d, 0600); err != nil {
			b.t.Fatal(err)
		}
		return p
	}
	args := []string{"--bridge", b.cfg.Bridge, "--source", benchSource, "--target", signed,
		"--key-file", write("target.key", []byte(base64.RawURLEncoding.EncodeToString(key))),
		"--counter-file", b.counter, "--image", write("image.bin", img), "--log", filepath.Join(dir, "transfer.jsonl"),
		"--pause-file", filepath.Join(dir, "pause.request"), "--windowed", "--block-size", "128", "--negotiate-profile",
		"--radio-profiles", b.profiles, "--board-id", fmt.Sprintf("0x%08X", board), "--expected-version", "bench"}
	if manifest != nil {
		args = append(args, "--manifest", write("manifest.bin", manifest))
	}
	args = append(args, extra...)
	journal, err := os.Create(filepath.Join(dir, "proxy.log"))
	if err != nil {
		b.t.Fatal(err)
	}
	defer journal.Close()
	open := func(path string) (otaPort, error) {
		port, err := openOTAPort(path)
		if err != nil {
			return nil, err
		}
		return &proxy{otaPort: port, key: key, tamper: tamper, onSend: onSend, journal: journal}, nil
	}
	// A session that ended without RELEASE stays armed until 60 s without
	// a command (rf_ota.cpp): a new HELLO before that gets BUSY.
	if b.sessions > 0 {
		time.Sleep(65 * time.Second)
	}
	b.sessions++
	n := con.mark()
	var out bytes.Buffer
	err = runNative(args, &out, open, wallClock{}, preparationConfig{Signer: b.signer})
	os.WriteFile(filepath.Join(dir, "engine.out"), out.Bytes(), 0600)
	time.Sleep(2 * time.Second) // last console lines
	st := con.statuses(n)
	b.t.Logf("%s: engine error: %v; station: %s", name, err, strings.Join(st, ", "))
	return err, st
}

func expect(t *testing.T, name string, err error, text string, st []string, want string) {
	t.Helper()
	if text != "" && (err == nil || !strings.Contains(err.Error(), text)) {
		t.Errorf("%s: engine error %v, want %q", name, err, text)
	}
	for _, s := range st {
		if s == want {
			return
		}
	}
	t.Errorf("%s: station log %v has no %q", name, st, want)
}

func TestBenchSignedManifest(t *testing.T) {
	dir := os.Getenv("OTA_BENCH_DIR")
	if dir == "" {
		t.Fatal("set OTA_BENCH_DIR")
	}
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no Graywolf signing key", err)
	}
	priv, err := signing.private()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.TargetBoard != "ttgo-lora32-v21" || cfg.Via != "" {
		t.Fatalf("unexpected bench settings %+v %v", cfg, err)
	}
	store, err := configstore.Open(benchDB)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := remoteactions.NewCommandCredentialStore(store.DB()).GetByTarget(context.Background(), benchTarget)
	if err != nil || cred.SignedTarget != benchSigned {
		t.Fatal("BALEST credential", err)
	}
	key, err := base64.RawURLEncoding.DecodeString(cred.SecretBase64URL)
	if err != nil || len(key) != 32 {
		t.Fatal("BALEST key")
	}
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	b := &bench{t: t, dir: dir, cfg: cfg, key: key, signing: signing, priv: priv, counter: filepath.Join(dir, "counter")}
	b.profiles = filepath.Join(dir, "profiles.json")
	if err = os.WriteFile(b.profiles, profiles, 0600); err != nil {
		t.Fatal(err)
	}
	b.console = openConsole(t, dir)
	pub := base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	installKey := func() {
		t.Log(b.console.command(t, fmt.Sprintf("OTASIGNKEY 1 %d %s", signing.KeyID, pub), "OTASIGNKEY_"))
	}
	t.Log(b.console.command(t, "OTASIGNREQUIRE ON", "OTASIGNREQUIRE_"))
	t.Log(b.console.command(t, "OTASIGN?", "OTASIGN policy"))

	const ttgo, heltec = 0x54474732, 0x484C5633
	now := uint32(time.Now().Unix())
	small := b.image(1, 3)
	valid := b.manifest(small, ttgo, now, priv, signing.KeyID)

	// Start from a clean application slot: no resume point of an older test.
	err, st := b.run("00-cleanup", small, valid, ttgo, []string{"--replace-existing"}, nil,
		oneShot(func(op byte, _ uint32) bool { return op == opManifest || op == opWindowStart }))
	expect(t, "initial cleanup", nil, "", st, "op=5 status=0")

	// Unsigned image while signatures are required.
	err, st = b.run("01-unsigned", small, nil, ttgo, nil, nil, nil)
	expect(t, "unsigned", err, "requires an operator-signed manifest", st, "op=15 status=8")

	// Signature byte altered.
	bad := append([]byte{}, valid...)
	bad[manifestSigned+5] ^= 1
	err, st = b.run("02-signature", small, bad, ttgo, nil, nil, nil)
	expect(t, "signature", err, "rejected the manifest signature", st, "op=43 status=6")

	// Key id unknown to the station.
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))
	err, st = b.run("03-unknown-key", small, b.manifest(small, ttgo, now, other, signing.KeyID+1), ttgo, nil, nil, nil)
	expect(t, "unknown key", err, "does not hold this signing key", st, "op=43 status=7")

	// Delta package: Graywolf refuses it, the station must too.
	err, st = b.run("04-delta", small, valid, ttgo, nil, func(op byte, p []byte) (byte, []byte) {
		if op == opManifest {
			p[2] = 1
			return op, p
		}
		return op, nil
	}, nil)
	expect(t, "delta", err, "does not accept this manifest", st, "op=43 status=10")

	// WINDOW_START names another image than the signed one.
	err, st = b.run("05-image", small, valid, ttgo, nil, func(op byte, p []byte) (byte, []byte) {
		if op == opWindowStart {
			p[4] ^= 1
			return op, p
		}
		return op, nil
	}, nil)
	expect(t, "modified image", err, "does not match the signed manifest", st, "op=15 status=9")

	// Image signed for the Heltec, sent to the TTGO's application slot.
	heltecImg := b.image(2, 3)
	err, st = b.run("06-board", heltecImg, b.manifest(heltecImg, heltec, now, priv, signing.KeyID), heltec, nil, nil, nil)
	expect(t, "wrong board", err, "built for another board", st, "op=15 status=11")

	// The old START command (op 1, same 40-byte body), after an accepted
	// manifest. The station answers op 1, which the engine does not await:
	// its next send is refused once to end the session.
	sentLegacy := false
	err, st = b.run("07-legacy-start", small, valid, ttgo, nil, func(op byte, p []byte) (byte, []byte) {
		if op == opWindowStart && !sentLegacy {
			sentLegacy = true
			return 1, p
		}
		return op, nil
	}, oneShot(func(op byte, _ uint32) bool { return sentLegacy && op == opWindowStart }))
	expect(t, "legacy START", nil, "", st, "op=1 status=8")

	// Interrupted transfer: pause once the first page is durable.
	pause := filepath.Join(dir, "08-pause", "pause.request")
	err, st = b.run("08-pause", small, valid, ttgo, nil, nil, func(op byte, offset uint32) error {
		if op == opWindowData && offset >= 4096 {
			os.WriteFile(pause, []byte("pause"), 0600)
		}
		return nil
	})
	t.Logf("pause: %v", st)

	// Resume with the same image signed again (new issue time).
	err, st = b.run("09-resigned", small, b.manifest(small, ttgo, now+1, priv, signing.KeyID), ttgo, nil, nil, nil)
	expect(t, "re-signed resume", err, "does not match the signed manifest", st, "op=15 status=9")

	// Key removed before the resume: the original manifest loses its rights.
	t.Log(b.console.command(t, "OTASIGNKEY 1 CLEAR", "OTASIGNKEY_"))
	err, st = b.run("10-revoked-resume", small, valid, ttgo, nil, nil, nil)
	expect(t, "revoked at resume", err, "does not hold this signing key", st, "op=43 status=7")
	installKey()

	// Resume with the original manifest. A random image fails WINDOW_FINISH
	// (esp_image_verify), so activation is tested with a firmware image in
	// TestBenchSignedTransfer.
	err, st = b.run("11-resume", small, valid, ttgo, nil, nil, nil)
	expect(t, "resume with the original manifest", nil, "", st, "op=15 status=0")
	expect(t, "random image refused at finish", nil, "", st, "op=18 status=4")

	// Leave no candidate behind: discard it (ABORT), stop before a new start.
	err, st = b.run("12-cleanup", small, valid, ttgo, []string{"--replace-existing"}, nil,
		oneShot(func(op byte, _ uint32) bool { return op == opManifest || op == opWindowStart }))
	expect(t, "cleanup", nil, "", st, "op=5 status=0")
	t.Log(b.console.command(t, "OTASIGN?", "OTASIGN policy"))
}

// oneShot refuses one send matching stop, so the engine ends its session
// and still restores the radio profiles with the following sends.
func oneShot(stop func(byte, uint32) bool) func(byte, uint32) error {
	done := false
	return func(op byte, offset uint32) error {
		if !done && stop(op, offset) {
			done = true
			return errors.New("bench: session stopped here")
		}
		return nil
	}
}

const genatxConsole = "/dev/serial/by-id/usb-Silicon_Labs_CP2102_USB_to_UART_Bridge_Controller_0001-if00-port0"

func credential(t *testing.T, store *configstore.Store, target, signed string) []byte {
	cred, err := remoteactions.NewCommandCredentialStore(store.DB()).GetByTarget(context.Background(), target)
	if err != nil || cred.SignedTarget != signed {
		t.Fatal(target, "credential", err)
	}
	key, err := base64.RawURLEncoding.DecodeString(cred.SecretBase64URL)
	if err != nil || len(key) != 32 {
		t.Fatal(target, "key")
	}
	return key
}

func want(t *testing.T, step string, err error, st []string, statuses ...string) {
	t.Helper()
	for _, w := range statuses {
		found := false
		for _, s := range st {
			found = found || s == w
		}
		if !found {
			t.Fatalf("%s: station log %v has no %q (engine error %v)", step, st, w, err)
		}
	}
}

// TestBenchSignedTransfer: firmware images, through GENATX's depot.
// OTA_BENCH_IMAGE is the TTGO firmware.bin (with its board marker).
func TestBenchSignedTransfer(t *testing.T) {
	dir, imagePath := os.Getenv("OTA_BENCH_DIR"), os.Getenv("OTA_BENCH_IMAGE")
	if dir == "" || imagePath == "" {
		t.Fatal("set OTA_BENCH_DIR and OTA_BENCH_IMAGE")
	}
	image, err := os.ReadFile(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no Graywolf signing key", err)
	}
	priv, _ := signing.private()
	pub := base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	const ttgo = 0x54474732
	// Graywolf's own signing path: board marker, then signed or reused manifest.
	manifest, err := s.signImage(image, ttgo, "4.0.2RXT-OTA2.3")
	if err != nil || manifest == nil {
		t.Fatal("signImage", err)
	}
	again, err := s.signImage(image, ttgo, "4.0.2RXT-OTA2.3")
	if err != nil || !bytes.Equal(again, manifest) {
		t.Fatal("manifest not reused byte for byte", err)
	}
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.TargetBoard != "ttgo-lora32-v21" || cfg.Via != "" {
		t.Fatalf("unexpected bench settings %+v %v", cfg, err)
	}
	store, err := configstore.Open(benchDB)
	if err != nil {
		t.Fatal(err)
	}
	balestKey := credential(t, store, benchTarget, benchSigned)
	genatxKey := credential(t, store, "GENATX", "F4MLV-15")
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	b := &bench{t: t, dir: dir, cfg: cfg, key: balestKey, signing: signing, priv: priv, counter: filepath.Join(dir, "counter")}
	b.profiles = filepath.Join(dir, "profiles.json")
	if err = os.WriteFile(b.profiles, profiles, 0600); err != nil {
		t.Fatal(err)
	}
	b.console = openConsole(t, dir)
	genatx := openConsoleAt(t, dir, genatxConsole, "genatx-console.log")
	balestKeyOn := func() {
		t.Log(b.console.command(t, fmt.Sprintf("OTASIGNKEY 1 %d %s", signing.KeyID, pub), "OTASIGNKEY_SAVED"))
	}
	balestKeyOff := func() { t.Log(b.console.command(t, "OTASIGNKEY 1 CLEAR", "OTASIGNKEY_CLEARED")) }
	t.Log("GENATX", genatx.command(t, "OTASIGNREQUIRE ON", "OTASIGNREQUIRE_SAVED"))
	t.Log("GENATX", genatx.command(t, "OTASIGN?", "OTASIGN policy=required"))
	t.Log("BALEST", b.console.command(t, "OTASIGN?", "OTASIGN policy=required"))
	serve := []string{"--serve-from", "F4MLV-15", "--serve-address", "F4MLV-15", "--serve-key-file", filepath.Join(dir, "genatx.key")}
	if err = os.WriteFile(filepath.Join(dir, "genatx.key"), []byte(base64.RawURLEncoding.EncodeToString(genatxKey)), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Signed TTGO image into GENATX's depot slot 2 (slot 1 kept).
	err, st := b.runTo("F4MLV-15", genatxKey, genatx, "20-depot", image, manifest, ttgo, []string{"--depot-slot", "1", "--replace-existing"}, nil, nil)
	if err != nil {
		t.Fatal("depot:", err)
	}
	want(t, "depot", err, st, "op=43 status=0", "op=15 status=0", "op=18 status=0")

	// 2. Served by GENATX to BALEST; key removed just before activation.
	removed := false
	err, st = b.run("21-served-revoked-activation", image, manifest, ttgo, append([]string{"--replace-existing"}, serve...), nil, func(op byte, _ uint32) error {
		if op == opWindowActivate && !removed {
			removed = true
			balestKeyOff()
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "does not hold this signing key") {
		t.Fatal("activation without the key:", err)
	}
	want(t, "served transfer then revoked activation", err, st, "op=43 status=0", "op=15 status=0", "op=18 status=0", "op=19 status=7")

	// 3. Key back: resume at the end, activate, roll back, remove the key
	// before REACTIVATE.
	balestKeyOn()
	removed = false
	err, st = b.run("22-revoked-reactivation", image, manifest, ttgo, []string{"--exercise-confirm-timeout"}, nil, func(op byte, _ uint32) error {
		if op == 10 && !removed {
			removed = true
			balestKeyOff()
		}
		return nil
	})
	want(t, "activation then revoked reactivation", err, st, "op=43 status=0", "op=18 status=0", "op=19 status=0", "op=10 status=7")

	// 4. Key back: complete served update from the depot, rollback exercise,
	// signed reactivation and confirmation.
	balestKeyOn()
	err, st = b.run("23-served-complete", image, manifest, ttgo, append([]string{"--replace-existing", "--exercise-confirm-timeout"}, serve...), nil, nil)
	if err != nil {
		t.Fatal("complete served update:", err)
	}
	want(t, "complete served update", err, st, "op=43 status=0", "op=15 status=0", "op=18 status=0", "op=19 status=0", "op=10 status=0", "op=7 status=0")
	t.Log("BALEST", b.console.command(t, "OTASIGN?", "OTASIGN policy"))
}

// TestBenchUnreadablePolicy needs the RFOTA_DIAGNOSTICS build on BALEST
// (OTASIGNCORRUPT). An unreadable policy or key slot must block every radio
// installation with STORAGE (3), signed or not.
func TestBenchUnreadablePolicy(t *testing.T) {
	dir := os.Getenv("OTA_BENCH_DIR")
	if dir == "" {
		t.Fatal("set OTA_BENCH_DIR")
	}
	s := New(benchRoot, nil)
	signing, ok, err := s.signingKey()
	if err != nil || !ok {
		t.Fatal("no Graywolf signing key", err)
	}
	priv, _ := signing.private()
	pub := base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	cfg, err := s.Settings(benchTarget)
	if err != nil || cfg.TargetBoard != "ttgo-lora32-v21" || cfg.Via != "" {
		t.Fatalf("unexpected bench settings %+v %v", cfg, err)
	}
	store, err := configstore.Open(benchDB)
	if err != nil {
		t.Fatal(err)
	}
	profiles, _ := json.Marshal(struct {
		Normal       Profile  `json:"normal"`
		Transfer     Profile  `json:"transfer"`
		TargetNormal *Profile `json:"target_normal,omitempty"`
	}{cfg.Normal, cfg.Transfer, cfg.TargetNormal})
	b := &bench{t: t, dir: dir, cfg: cfg, key: credential(t, store, benchTarget, benchSigned), signing: signing, priv: priv, counter: filepath.Join(dir, "counter")}
	b.profiles = filepath.Join(dir, "profiles.json")
	if err = os.WriteFile(b.profiles, profiles, 0600); err != nil {
		t.Fatal(err)
	}
	b.console = openConsole(t, dir)
	const ttgo = 0x54474732
	small := b.image(3, 3)
	valid := b.manifest(small, ttgo, uint32(time.Now().Unix()), priv, signing.KeyID)

	t.Log(b.console.command(t, "OTASIGNCORRUPT POLICY", "OTASIGNCORRUPT_DONE"))
	t.Log(b.console.command(t, "OTASIGN?", "OTASIGN policy=unreadable"))
	// The WebUI reads the same policy: it must report it as unreadable.
	resp, err := http.Get("http://192.168.1.165/configuration.json")
	if err != nil {
		t.Fatal("BALEST WebUI:", err)
	}
	var conf struct {
		OtaSigning struct {
			Unreadable bool `json:"unreadable"`
		} `json:"otaSigning"`
	}
	err = json.NewDecoder(resp.Body).Decode(&conf)
	resp.Body.Close()
	if err != nil || !conf.OtaSigning.Unreadable {
		t.Fatalf("WebUI otaSigning.unreadable=%v (HTTP %d, %v)", conf.OtaSigning.Unreadable, resp.StatusCode, err)
	}
	t.Log("WebUI: otaSigning.unreadable=true")
	err, st := b.run("30-policy-signed", small, valid, ttgo, nil, nil, nil)
	want(t, "unreadable policy, signed image", err, st, "op=43 status=3")
	err, st = b.run("31-policy-unsigned", small, nil, ttgo, nil, nil, nil)
	want(t, "unreadable policy, unsigned image", err, st, "op=15 status=3")

	t.Log(b.console.command(t, "OTASIGNREQUIRE ON", "OTASIGNREQUIRE_SAVED"))
	t.Log(b.console.command(t, "OTASIGNCORRUPT KEY", "OTASIGNCORRUPT_DONE"))
	t.Log(b.console.command(t, "OTASIGN?", "OTASIGN policy=required"))
	err, st = b.run("32-key-signed", small, valid, ttgo, nil, nil, nil)
	want(t, "unreadable key slot, signed image", err, st, "op=43 status=3")

	t.Log(b.console.command(t, fmt.Sprintf("OTASIGNKEY 1 %d %s", signing.KeyID, pub), "OTASIGNKEY_SAVED"))
	t.Log(b.console.command(t, "OTASIGN?", "OTASIGN policy=required key1="))
	// Leave no resume point of the small image behind.
	err, st = b.run("33-cleanup", small, valid, ttgo, []string{"--replace-existing"}, nil,
		oneShot(func(op byte, _ uint32) bool { return op == opManifest || op == opWindowStart }))
	want(t, "cleanup", err, st, "op=5 status=0")
}
