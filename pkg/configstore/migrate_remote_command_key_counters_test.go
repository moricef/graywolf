package configstore

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateRemoteCommandKeyCountersSeedsFromEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "graywolf.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("A", 43)
	for _, row := range []struct {
		target  string
		counter int
	}{{"ONIONX", 70}, {"SPARE", 12}} {
		if err := s.DB().Exec(`INSERT INTO remote_command_credentials
			(name,target_call,signed_target,secret_b64url,key_id,last_counter,created_at,updated_at)
			VALUES (?,?,'N7UV',?,'A',?,'2026-12-01','2026-12-01')`, row.target, row.target, key, row.counter).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DB().Exec("DROP TABLE remote_command_key_counters").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB().Exec("PRAGMA user_version=32").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var counter int
	if err := s.DB().Raw(`SELECT last_counter FROM remote_command_key_counters WHERE key_hash = ?`, commandKeyHash(key)).Scan(&counter).Error; err != nil {
		t.Fatal(err)
	}
	if counter != 70 {
		t.Fatalf("seeded counter %d, want 70", counter)
	}
}
