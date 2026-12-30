package radioota

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"encoding/json"
)

// The part of the radio-ota folder that a backup carries: the operator's keys,
// the station settings and the session counters. Firmware images, patches,
// campaigns and past transfers (which hold copies of command keys) stay out.
var portableName = regexp.MustCompile(`^(network-route\.key|` + regexp.QuoteMeta(signingKeyFile) + `|stations/[0-9a-f]{64}\.json|counters/[0-9a-f]{64}\.counter)$`)

const (
	restoreSuffix    = ".restore"
	preRestoreSuffix = ".pre-restore"
	restoreMarker    = "applying"
	// MaxBackupFileBytes bounds each file read from a backup.
	MaxBackupFileBytes = 1 << 20
)

// IsBackupFile reports whether name (slash-separated, relative to the radio-ota
// folder) belongs in a backup.
func IsBackupFile(name string) bool { return portableName.MatchString(name) }

// Busy reports whether an update or a campaign is running.
func (s *Service) Busy() bool {
	if s.Active() {
		return true
	}
	c := s.Campaign()
	return c != nil && c.State == CampaignRunning
}

// BackupFiles returns the files to put in a backup, by name.
func (s *Service) BackupFiles() (map[string][]byte, error) { return portableFiles(s.root) }

func portableFiles(root string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, os.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if d.IsDir() {
			if name != "." && name != "stations" && name != "counters" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !IsBackupFile(name) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[name] = b
		return nil
	})
	return files, err
}

func parseCounter(b []byte) (uint64, error) {
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
}

func checkBackupFile(name string, b []byte) error {
	var err error
	switch {
	case !IsBackupFile(name):
		err = errors.New("unexpected file")
	case name == signingKeyFile:
		_, err = parseSigningKey(b)
	case name == "network-route.key":
		if !routeKeyPattern.MatchString(strings.TrimSpace(string(b))) {
			err = errors.New("not a route key")
		}
	case path.Dir(name) == "counters":
		_, err = parseCounter(b)
	default:
		var cfg Settings
		err = json.Unmarshal(b, &cfg)
	}
	if err != nil {
		return fmt.Errorf("radio-ota/%s: %w", name, err)
	}
	return nil
}

var routeKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// StageRestore checks the files of a backup and stores them beside the
// radio-ota folder, to be put in place by ApplyPendingRestore at startup.
func StageRestore(root string, files map[string][]byte) error {
	for name, b := range files {
		if err := checkBackupFile(name, b); err != nil {
			return err
		}
	}
	if err := DiscardPendingRestore(root); err != nil {
		return err
	}
	staged := root + restoreSuffix
	if err := os.MkdirAll(staged, 0700); err != nil {
		return err
	}
	for name, b := range files {
		if err := write(filepath.Join(staged, filepath.FromSlash(name)), b); err != nil {
			_ = DiscardPendingRestore(root)
			return err
		}
	}
	return nil
}

// DiscardPendingRestore forgets a staged restore.
func DiscardPendingRestore(root string) error { return os.RemoveAll(root + restoreSuffix) }

// ApplyPendingRestore puts a staged restore in place. The keys and settings
// become those of the backup; the previous ones are kept in the
// ".pre-restore" folder. A counter never goes down, since a station refuses a
// session counter it has already seen. Interrupted, it resumes at the next
// startup without losing the previous files.
func ApplyPendingRestore(root string) (bool, error) {
	staged := root + restoreSuffix
	if _, err := os.Stat(staged); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	restored, err := portableFiles(staged)
	if err != nil {
		return false, err
	}
	current, err := portableFiles(root)
	if err != nil {
		return false, err
	}
	marker := filepath.Join(staged, restoreMarker)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		previous := root + preRestoreSuffix
		if err := os.RemoveAll(previous); err != nil {
			return false, err
		}
		for name, b := range current {
			if err := write(filepath.Join(previous, filepath.FromSlash(name)), b); err != nil {
				return false, err
			}
		}
		if err := write(marker, nil); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	for name, b := range restored {
		if path.Dir(name) == "counters" {
			value, err := parseCounter(b)
			if err != nil {
				return false, err
			}
			if old, err := parseCounter(current[name]); err == nil && old >= value {
				continue
			}
		}
		if err := write(filepath.Join(root, filepath.FromSlash(name)), b); err != nil {
			return false, err
		}
	}
	for name := range current {
		if _, kept := restored[name]; kept || path.Dir(name) == "counters" {
			continue
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(name))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, os.RemoveAll(staged)
}
