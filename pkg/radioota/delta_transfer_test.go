package radioota

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func patchTransfer(t *testing.T, p *fakeOTA, base [32]byte) (string, []byte, error) {
	t.Helper()
	p.signing = true
	p.image = bytes.Repeat([]byte{0x6b}, 20000)
	p.image[0] = 0xe9
	copy(p.image[256:], imageBoardMarker+"HLV3")
	p.sha = sha256.Sum256([]byte("running"))
	patch := bytes.Repeat([]byte{0x31, 0x32, 0x33}, 3000)
	_, raw, _ := deltaForTest(t, p.image, p.board, base)
	args := nativeArgs(t, p)
	dir := t.TempDir()
	for name, b := range map[string][]byte{"patch": patch, "manifest": raw} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	args = append(args, "--manifest", filepath.Join(dir, "manifest"), "--delta-patch", filepath.Join(dir, "patch"), "--depot-slot", "0")
	var out bytes.Buffer
	err := runNative(args, &out, func(string) (otaPort, error) { return p, nil }, p.clock)
	return out.String(), patch, err
}

func TestPatchAppliedThenActivated(t *testing.T) {
	// "query-timeout" loses the link: the slot must be selected again.
	for _, fault := range []string{"", "hole", "query-timeout", "apply-lost"} {
		t.Run(fault, func(t *testing.T) {
			p := newFakeOTA(0x484c5633)
			p.patchRoom, p.fault = 0x1e0000, fault
			out, patch, err := patchTransfer(t, p, sha256.Sum256([]byte("running")))
			if err != nil {
				t.Fatal(err, out)
			}
			if !bytes.Equal(p.received, patch) || p.patchImage != uint32(len(p.image)) || !strings.Contains(out, `"event":"delta_stored"`) {
				t.Fatal("patch not received with its image size", p.patchImage, out)
			}
			for i, slot := range p.startDepots {
				if slot != 1 || !p.startsSigned[i] {
					t.Fatalf("WINDOW_START %d: slot=%d signed=%v", i, slot, p.startsSigned[i])
				}
			}
			if fault == "query-timeout" && len(p.startDepots) < 2 {
				t.Fatal("no link recovery exercised")
			}
			for _, event := range []string{"delta_progress", "delta_applied", "radio_confirmed", "post_install_verified"} {
				if !strings.Contains(out, `"event":"`+event+`"`) {
					t.Fatal("missing", event, out)
				}
			}
			if p.pending || p.running == 0x10000 || p.activateOffset != uint32(len(patch)) {
				t.Fatal("rebuilt image not activated and confirmed", p.running, p.activateOffset)
			}
		})
	}
}

func TestPatchRefusals(t *testing.T) {
	running := sha256.Sum256([]byte("running"))
	for name, c := range map[string]struct {
		room  uint32
		fault string
		base  [32]byte
		want  string
	}{
		"other base":     {0x1e0000, "", sha256.Sum256([]byte("other")), "delta base mismatch"},
		"older firmware": {0x1e0000, "no-delta", running, "cannot receive a patch"},
		"no patch area":  {0, "", running, "cannot receive a patch"},
		"too large":      {4096, "", running, "exceeds the 4096 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newFakeOTA(0x484c5633)
			p.patchRoom, p.fault = c.room, c.fault
			_, _, err := patchTransfer(t, p, c.base)
			if err == nil || !strings.Contains(err.Error(), c.want) || p.manifestCount != 0 || len(p.dataOffsets) != 0 {
				t.Fatal(err, p.manifestCount, len(p.dataOffsets))
			}
		})
	}
}

// A slot that keeps a transfer signed with another manifest answers status 9.
func TestPatchStorageOccupiedNamesTheRemedy(t *testing.T) {
	p := newFakeOTA(0x484c5633)
	p.patchRoom, p.fault = 0x1e0000, "storage-occupied"
	_, _, err := patchTransfer(t, p, sha256.Sum256([]byte("running")))
	if err == nil || !strings.Contains(err.Error(), "tick Discard the previous inactive candidate") || !deltaRefusal(err.Error()) || len(p.dataOffsets) != 0 {
		t.Fatal(err, len(p.dataOffsets))
	}
}

func TestPatchNotAppliedIsNeverActivated(t *testing.T) {
	p := newFakeOTA(0x484c5633)
	p.patchRoom, p.fault = 0x1e0000, "apply-failed"
	_, _, err := patchTransfer(t, p, sha256.Sum256([]byte("running")))
	if err == nil || !strings.Contains(err.Error(), "could not rebuild") || p.running != 0x10000 || bytes.IndexByte(p.ops, opWindowActivate) >= 0 {
		t.Fatal(err, p.ops)
	}
}
