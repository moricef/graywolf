package app

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

func TestScannerArgs(t *testing.T) {
	c := configstore.Dec406Config{UDPAddr: "127.0.0.1:4060", FreqStartMHz: 406, FreqEndMHz: 406.1, Gain: -1}
	want := []string{"406M", "406.1M", "--json", "udp://127.0.0.1:4060", "--alert-delivery", "json", "--stop-on-eof"}
	if got := scannerArgs(c); !reflect.DeepEqual(got, want) {
		t.Fatalf("auto gain: %v", got)
	}
	c.Gain, c.PPM, c.Station = 20, 3, "local"
	want = []string{"406M", "406.1M", "20", "3", "--station", "local", "--json", "udp://127.0.0.1:4060", "--alert-delivery", "json", "--stop-on-eof"}
	if got := scannerArgs(c); !reflect.DeepEqual(got, want) {
		t.Fatalf("gain and ppm: %v", got)
	}
}

// A fake decoder: prints its arguments, then waits for its stdin to close.
func TestScannerStartsAndStops(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dec406_scan")
	script := "#!/bin/sh\necho args \"$@\"\ncat >/dev/null\necho stopped\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &scannerSupervisor{logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), dataDir: dir}
	c := configstore.Dec406Config{Enabled: true, ScannerEnabled: true, ScannerPath: path,
		UDPAddr: "127.0.0.1:4060", FreqStartMHz: 406, FreqEndMHz: 406.1, Gain: -1,
		SMTPServer: "smtp.example:587", SMTPUser: "u", SMTPPassword: "p", Recipients: "r@example"}
	if err := s.apply(c); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !s.status().Running || len(s.log()) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("not running: %+v %v", s.status(), s.log())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(s.log()[0], "udp://127.0.0.1:4060") {
		t.Fatalf("log: %v", s.log())
	}
	c.ScannerEnabled = false
	s.apply(c)
	if st := s.status(); st.Running || !strings.Contains(st.LastExit, "exited normally") {
		t.Fatalf("after stop: %+v", st)
	}
	if l := s.log(); l[len(l)-1] != "stopped" {
		t.Fatalf("no clean stop: %v", l)
	}
	t.Setenv("PATH", t.TempDir()) // no installed decoder to fall back on
	c.ScannerEnabled, c.ScannerPath = true, filepath.Join(dir, "missing")
	if err := s.apply(c); err == nil {
		t.Fatal("missing binary accepted")
	}
}

// Settings restored from another computer name a path that does not exist
// here: the installed decoder is used instead.
func TestResolveScannerPath(t *testing.T) {
	dir := t.TempDir()
	installed := filepath.Join(dir, "dec406_scan")
	if runtime.GOOS == "windows" {
		installed += ".exe"
	}
	if err := os.WriteFile(installed, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	own := filepath.Join(t.TempDir(), "mine")
	if err := os.WriteFile(own, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	for saved, want := range map[string]string{
		"": installed, filepath.Join(dir, "elsewhere", "dec406_scan"): installed, own: own,
	} {
		if got := resolveScannerPath(saved); got != want {
			t.Errorf("%q: got %q, want %q", saved, got, want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if got := resolveScannerPath("/gone"); got != "/gone" {
		t.Errorf("nothing installed: %q", got)
	}
}
