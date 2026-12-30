package radioota

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The same vectors as the firmware's test_version_order.cpp.
func TestOlderVersion(t *testing.T) {
	b, err := os.ReadFile("testdata/version_order.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, line := range lines {
		f := strings.Fields(line)
		if olderVersion(f[0], f[1]) != (f[2] == "older") {
			t.Error(line)
		}
	}
	if len(lines) != 11 {
		t.Fatal(len(lines))
	}
}

func TestOlderVersionNeedsConsent(t *testing.T) {
	for _, mode := range []string{"refused", "accepted", "same", "depot", "signed", "signed-before-check"} {
		t.Run(mode, func(t *testing.T) {
			p := newFakeOTA(0x54474732)
			p.image = bytes.Repeat([]byte{0xa7}, 8500)
			p.version, p.newVersion = "4.0.2RXT-OTA2.13", "4.0.2RXT-OTA2.9"
			if mode == "same" {
				p.newVersion = p.version
			}
			args := nativeArgs(t, p)
			args[slices.Index(args, "--expected-version")+1] = p.newVersion
			switch mode {
			case "signed", "signed-before-check":
				p.signing, p.inflates, p.refusesConsent = true, true, mode != "signed"
				key, _ := vectorManifest(t)
				signed, err := SignManifest(Manifest{KeyID: 7, Board: p.board, Size: uint32(len(p.image)), SHA256: sha256.Sum256(p.image), Version: p.newVersion}, key)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(t.TempDir(), "manifest.bin")
				if err = os.WriteFile(path, signed, 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--manifest", path, "--allow-older")
			case "accepted":
				args = append(args, "--allow-older")
			case "depot":
				args = append(args, "--depot-slot", "1")
			}
			var out bytes.Buffer
			err := runNative(args, &out, func(string) (otaPort, error) { return p, nil }, p.clock)
			if mode == "refused" {
				if err == nil || !strings.Contains(err.Error(), "already runs 4.0.2RXT-OTA2.13") || p.manifestCount != 0 || bytes.Contains(p.ops, []byte{opPrepare}) {
					t.Fatal(err, p.manifestCount)
				}
				return
			}
			if err != nil {
				t.Fatal(err, out.String())
			}
			want := map[string][]uint32{"signed": {1}, "signed-before-check": {1, 0}}[mode]
			if !slices.Equal(p.consents, want) {
				t.Fatal("consents", p.consents)
			}
		})
	}
}
