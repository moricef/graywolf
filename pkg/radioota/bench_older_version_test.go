//go:build otabench

package radioota

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// TestBenchOlderVersion offers a station, over the air, manifests signed by
// the operator for its running version and for an older one, without
// Graywolf's own check. Each run stops before WINDOW_START: nothing is written.
// OTA_BENCH_ROOT is a copy of the Graywolf OTA folder.
func TestBenchOlderVersion(t *testing.T) {
	root := os.Getenv("OTA_BENCH_ROOT")
	if root == "" || root == benchRoot {
		t.Fatal("OTA_BENCH_ROOT must be a copy")
	}
	const target, signed, board = "GENATX", "F4MLV-15", uint32(0x484C5633)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s := New(root, nil)
	signing, ok, err := s.signingKey()
	must(err)
	if !ok {
		t.Fatal("no signing key")
	}
	priv, err := signing.private()
	must(err)
	cfg, err := s.Settings(target)
	must(err)
	store, err := configstore.Open(benchDB)
	must(err)
	cred, err := remoteactions.NewCommandCredentialStore(store.DB()).GetByTarget(context.Background(), target)
	must(err)
	if cred.SignedTarget != signed {
		t.Fatal("unexpected station", cred.SignedTarget)
	}
	secret, err := base64.RawURLEncoding.DecodeString(cred.SecretBase64URL)
	must(err)
	dir := filepath.Join(root, "older")
	must(os.MkdirAll(dir, 0700))
	profiles, _ := json.Marshal(struct {
		Normal   Profile `json:"normal"`
		Transfer Profile `json:"transfer"`
	}{cfg.Normal, cfg.Transfer})
	b := &bench{t: t, dir: dir, cfg: cfg, key: secret, counter: filepath.Join(root, "counters", key(benchSource+"\x00"+signed)+".counter"),
		profiles: filepath.Join(dir, "profiles.json")}
	must(os.WriteFile(b.profiles, profiles, 0600))
	image := b.image(3, 2)
	for _, c := range []struct{ version, want string }{
		{"4.0.2RXT-OTA2.13", "status=13"},
		{"4.0.2RXT-OTA2.14", "session stopped here"},
	} {
		m := Manifest{KeyID: signing.KeyID, Board: board, Size: uint32(len(image)), Issued: uint32(time.Now().Unix()), Version: c.version}
		m.SHA256 = sha256.Sum256(image)
		raw, err := SignManifest(m, priv)
		must(err)
		stop := oneShot(func(op byte, _ uint32) bool { return op == opWindowStart })
		err, _ = b.runTo(signed, secret, &console{}, c.version, image, b.manifest(image, board, m.Issued, priv, signing.KeyID), board, nil,
			func(op byte, _ []byte) (byte, []byte) {
				if op == opManifest {
					return op, raw
				}
				return op, nil
			}, stop)
		t.Logf("%s: %v (expected: %s)", c.version, err, c.want)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.version, err, c.want)
		}
	}
	// Graywolf's own check, after the authenticated HELLO.
	const old = "4.0.2RXT-OTA2.13"
	m := Manifest{KeyID: signing.KeyID, Board: board, Size: uint32(len(image)), SHA256: sha256.Sum256(image), Issued: uint32(time.Now().Unix()), Version: old}
	raw, err := SignManifest(m, priv)
	must(err)
	err, _ = b.runTo(signed, secret, &console{}, "graywolf", image, raw, board, []string{"--expected-version", old}, nil,
		oneShot(func(op byte, _ uint32) bool { return op == opManifest || op == opWindowStart }))
	if err == nil || !strings.Contains(err.Error(), "newer than") {
		t.Errorf("graywolf: %v", err)
	}
}
