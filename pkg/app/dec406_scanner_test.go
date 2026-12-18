package app

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

func TestScannerArgs(t *testing.T) {
	c := configstore.Dec406Config{UDPAddr: "127.0.0.1:4060", FreqStartMHz: 406, FreqEndMHz: 406.1, Gain: -1}
	want := []string{"406M", "406.1M", "--json", "udp://127.0.0.1:4060", "--mail-config", "m"}
	if got := scannerArgs(c, "m"); !reflect.DeepEqual(got, want) {
		t.Fatalf("auto gain: %v", got)
	}
	c.Gain, c.PPM, c.Station = 20, 3, "local"
	want = []string{"406M", "406.1M", "20", "3", "--station", "local", "--json", "udp://127.0.0.1:4060", "--mail-config", "m"}
	if got := scannerArgs(c, "m"); !reflect.DeepEqual(got, want) {
		t.Fatalf("gain and ppm: %v", got)
	}
}

// A fake decoder: prints its arguments, then waits for SIGINT.
func TestScannerStartsAndStops(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dec406_scan")
	script := "#!/bin/sh\necho args \"$@\"\ntrap 'echo stopped; exit 0' INT\nwhile :; do sleep 0.1; done\n"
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
	st, err := os.Stat(filepath.Join(dir, "dec406-mail.txt"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mail settings: %v %v", st, err)
	}
	c.ScannerEnabled = false
	s.apply(c)
	if st := s.status(); st.Running || !strings.Contains(st.LastExit, "exited normally") {
		t.Fatalf("after stop: %+v", st)
	}
	if l := s.log(); l[len(l)-1] != "stopped" {
		t.Fatalf("no clean stop: %v", l)
	}
	c.ScannerEnabled, c.ScannerPath = true, filepath.Join(dir, "missing")
	if err := s.apply(c); err == nil {
		t.Fatal("missing binary accepted")
	}
}
