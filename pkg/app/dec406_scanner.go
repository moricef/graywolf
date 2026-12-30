package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

const (
	scannerLogLines     = 300
	scannerRestartDelay = 10 * time.Second
	// a frame being decoded is finished first: 4 s seen on Windows 11
	scannerStopGrace = 15 * time.Second
	// time left to the SDR dongle after a stop (USB reset) before the next
	// decoder opens it; started at once, the new one failed to read it
	scannerReopenDelay = 2 * time.Second
)

// scannerSupervisor runs dec406_scan with the saved settings, restarts it
// when it exits on its own, and keeps its last output lines for the page.
type scannerSupervisor struct {
	logger *slog.Logger
	// dataDir is the decoder's working folder (graywolf's data folder).
	dataDir string

	mu        sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
	pid       int
	startedAt time.Time
	lastExit  string
	restarts  int
	lines     []string
}

type scannerStatus struct {
	Running   bool      `json:"running"`
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	LastExit  string    `json:"last_exit,omitempty"`
	Restarts  int       `json:"restarts"`
}

// scannerArgs builds the dec406_scan command line from the settings.
func scannerArgs(c configstore.Dec406Config) []string {
	mhz := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "M" }
	args := []string{mhz(c.FreqStartMHz), mhz(c.FreqEndMHz)}
	if c.Gain >= 0 || c.PPM != 0 {
		args = append(args, strconv.Itoa(c.Gain), strconv.Itoa(c.PPM))
	}
	if c.Station != "" {
		args = append(args, "--station", c.Station)
	}
	// alerts come back as JSON events; graywolf sends the mails
	return append(args, "--json", "udp://"+c.UDPAddr, "--alert-delivery", "json", "--stop-on-eof")
}

// findScanner looks for the installed decoder: next to graywolf (a Windows
// installation folder is not in the PATH), then in the PATH.
func findScanner() (string, error) {
	name := "dec406_scan"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if self, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(self), name)
		if checkScannerPath(p) == nil {
			return p, nil
		}
	}
	return exec.LookPath(name)
}

// resolveScannerPath returns the decoder to run: the saved path, or the
// installed decoder when that path is empty or no longer exists (settings
// restored from another computer, for example from Linux to Windows).
func resolveScannerPath(saved string) string {
	if saved != "" {
		if _, err := os.Stat(saved); err == nil || !os.IsNotExist(err) {
			return saved
		}
	}
	if p, err := findScanner(); err == nil {
		return p
	}
	return saved
}

func checkScannerPath(path string) error {
	if path == "" {
		return fmt.Errorf("no dec406_scan path given")
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Windows has no execute bit: an existing file is accepted there.
	if st.IsDir() || (runtime.GOOS != "windows" && st.Mode()&0o111 == 0) {
		return fmt.Errorf("%s is not an executable file", path)
	}
	return nil
}

func (s *scannerSupervisor) addLine(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, line)
	if len(s.lines) > scannerLogLines {
		s.lines = s.lines[len(s.lines)-scannerLogLines:]
	}
}

func (s *scannerSupervisor) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.lines...)
}

func (s *scannerSupervisor) status() scannerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return scannerStatus{Running: s.pid != 0, PID: s.pid, StartedAt: s.startedAt, LastExit: s.lastExit, Restarts: s.restarts}
}

// apply stops the running decoder and starts it again with c if it is
// to run. It returns once the previous process has exited.
func (s *scannerSupervisor) apply(c configstore.Dec406Config) error {
	stopped := s.stop()
	if !c.Enabled || !c.ScannerEnabled {
		return nil
	}
	c.ScannerPath = resolveScannerPath(c.ScannerPath)
	if err := checkScannerPath(c.ScannerPath); err != nil {
		s.mu.Lock()
		s.lastExit = err.Error()
		s.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.mu.Lock()
	s.cancel, s.done, s.restarts, s.lastExit = cancel, done, 0, ""
	s.mu.Unlock()
	go s.loop(ctx, c, done, stopped)
	return nil
}

// stop ends the decoder and reports whether one was running.
func (s *scannerSupervisor) stop() bool {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	<-done
	return true
}

func (s *scannerSupervisor) loop(ctx context.Context, c configstore.Dec406Config, done chan struct{}, wait bool) {
	defer close(done)
	if wait {
		select {
		case <-ctx.Done():
			return
		case <-time.After(scannerReopenDelay):
		}
	}
	for {
		s.runOnce(ctx, c)
		select {
		case <-ctx.Done():
			return
		case <-time.After(scannerRestartDelay):
			s.mu.Lock()
			s.restarts++
			s.mu.Unlock()
		}
	}
}

func (s *scannerSupervisor) runOnce(ctx context.Context, c configstore.Dec406Config) {
	args := scannerArgs(c)
	cmd := exec.Command(c.ScannerPath, args...)
	cmd.Dir = s.dataDir
	out, err := cmd.StdoutPipe()
	var stdin io.Closer
	if err == nil {
		stdin, err = cmd.StdinPipe()
	}
	if err == nil {
		cmd.Stderr = cmd.Stdout
		err = cmd.Start()
	}
	if err != nil {
		s.mu.Lock()
		s.lastExit = err.Error()
		s.mu.Unlock()
		s.logger.Warn("dec406_scan start", "err", err)
		return
	}
	s.mu.Lock()
	s.pid, s.startedAt = cmd.Process.Pid, time.Now()
	s.mu.Unlock()
	s.logger.Info("dec406_scan started", "pid", cmd.Process.Pid, "args", args)

	read := make(chan struct{})
	go func() {
		defer close(read)
		s.copyLines(out)
	}()
	exited := make(chan error, 1)
	go func() {
		<-read
		exited <- cmd.Wait()
	}()

	var werr error
	select {
	case werr = <-exited:
	case <-ctx.Done():
		// --stop-on-eof: closing its stdin lets dec406_scan stop the radio and
		// flush its JSON output, on Windows too, where SIGINT cannot be sent.
		_ = stdin.Close()
		select {
		case werr = <-exited:
		case <-time.After(scannerStopGrace):
			_ = cmd.Process.Kill()
			werr = <-exited
		}
	}
	msg := "exited normally"
	if werr != nil {
		msg = werr.Error()
	}
	s.mu.Lock()
	s.pid, s.lastExit = 0, fmt.Sprintf("%s: %s", time.Now().Format("15:04:05"), msg)
	s.mu.Unlock()
	s.logger.Info("dec406_scan stopped", "status", msg)
}

func (s *scannerSupervisor) copyLines(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		s.addLine(sc.Text())
	}
	// keep draining so the decoder never blocks on a full pipe
	_, _ = io.Copy(io.Discard, r)
}
