package radioota

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testCounter = "counters/6fa6d7985052fd690ade83954e6e262423623eb0afa73379bc15e4969a3a85ca.counter"

func TestBackupCarriesKeysAndSettingsOnly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "radio-ota")
	s := New(root, nil)
	if files, err := s.BackupFiles(); err != nil || len(files) != 0 {
		t.Fatalf("no folder: %v %v", files, err)
	}
	if _, err := s.GenerateSigningKey(3); err != nil {
		t.Fatal(err)
	}
	route := strings.Repeat("a", 43)
	for name, text := range map[string]string{
		"network-route.key": route + "\n", testCounter: "7\n", "stations/" + key("N0CALL-10") + ".json": `{"bridge":"COM4"}`,
		"transfers/x/target.key": "secret", "bases/y.bin": "image", "campaign/campaign.json": "{}", "stations/notes.txt": "no",
	} {
		if err := write(filepath.Join(root, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.BackupFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 || files["network-route.key"] == nil || files[signingKeyFile] == nil || files[testCounter] == nil {
		t.Fatalf("unexpected content: %v", len(files))
	}
}

func TestRestoreReplacesKeysAndNeverLowersACounter(t *testing.T) {
	root := filepath.Join(t.TempDir(), "radio-ota")
	oldRoute, newRoute := strings.Repeat("a", 43), strings.Repeat("b", 43)
	k, err := newSigningKey(1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s := New(root, nil)
	if err := s.storeSigningKey(k); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := write(filepath.Join(root, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	get := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	higher := "counters/" + key("other") + ".counter"
	put("network-route.key", oldRoute)
	put(testCounter, "900")
	put(higher, "10")
	put("transfers/x/job.json", "history")

	if err := StageRestore(root, map[string][]byte{"network-route.key": []byte("short")}); err == nil {
		t.Fatal("damaged route key accepted")
	}
	if err := StageRestore(root, map[string][]byte{"../graywolf.db": nil}); err == nil {
		t.Fatal("foreign file accepted")
	}
	if applied, err := ApplyPendingRestore(root); applied || err != nil {
		t.Fatal("refused backup left something to apply", err)
	}

	files := map[string][]byte{"network-route.key": []byte(newRoute), testCounter: []byte("500"), higher: []byte("20")}
	if err := StageRestore(root, files); err != nil {
		t.Fatal(err)
	}
	if get("network-route.key") != oldRoute {
		t.Fatal("staging changed the live key")
	}
	if applied, err := ApplyPendingRestore(root); !applied || err != nil {
		t.Fatal(applied, err)
	}
	if get("network-route.key") != newRoute || get(testCounter) != "900" || get(higher) != "20" {
		t.Fatal("wrong content after restore", get(testCounter), get(higher))
	}
	if get(signingKeyFile) != "" || get("transfers/x/job.json") != "history" {
		t.Fatal("signing key kept or past transfers lost")
	}
	saved := func(name string) bool {
		_, err := os.Stat(filepath.Join(root+preRestoreSuffix, name))
		return err == nil
	}
	if !saved("network-route.key") || !saved(signingKeyFile) {
		t.Fatal("previous keys not kept")
	}
	if applied, err := ApplyPendingRestore(root); applied || err != nil {
		t.Fatal("applied twice", err)
	}
}

func TestInterruptedRestoreKeepsPreviousKeys(t *testing.T) {
	root := filepath.Join(t.TempDir(), "radio-ota")
	oldRoute, newRoute := strings.Repeat("a", 43), strings.Repeat("b", 43)
	if err := StageRestore(root, map[string][]byte{"network-route.key": []byte(newRoute)}); err != nil {
		t.Fatal(err)
	}
	// Stopped after the first files were replaced: the safety copy and the
	// marker exist, and the live key is already the restored one.
	for p, text := range map[string]string{
		root + preRestoreSuffix + "/network-route.key": oldRoute, root + restoreSuffix + "/" + restoreMarker: "",
		root + "/network-route.key": newRoute,
	} {
		if err := write(p, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := ApplyPendingRestore(root); !applied || err != nil {
		t.Fatal(applied, err)
	}
	if b, _ := os.ReadFile(root + preRestoreSuffix + "/network-route.key"); string(b) != oldRoute {
		t.Fatal("previous key lost")
	}
}
