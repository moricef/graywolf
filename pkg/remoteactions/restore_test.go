package remoteactions

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

func TestRestoredCountersNeverGoBackAndAreAskedAgain(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := configstore.Open(filepath.Join(dir, "graywolf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	commands := NewCommandCredentialStore(store.DB())
	secret := strings.Repeat("A", 43)
	if err := commands.Create(ctx, &RemoteCommandCredential{Name: "digi", TargetCall: "N0CALL-10", SecretBase64URL: secret}); err != nil {
		t.Fatal(err)
	}
	send := func(s *CommandCredentialStore, n int) (last uint64) {
		t.Helper()
		for range n {
			if _, last, err = s.ReserveEnvelope(ctx, "N0CALL-10", "N0CALL-2", "EM=OFF"); err != nil {
				t.Fatal(err)
			}
		}
		return last
	}
	send(commands, 3)
	backup := filepath.Join(dir, "backup.db")
	if err := store.SnapshotTo(backup); err != nil {
		t.Fatal(err)
	}
	send(commands, 4) // commands signed after the backup
	if err := commands.ResyncRestoredCounters(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if err := configstore.ValidateConfigDB(backup); err != nil {
		t.Fatal(err)
	}
	restored, err := configstore.Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	after := NewCommandCredentialStore(restored.DB())
	if known, err := after.KeyCounterKnown(ctx, "N0CALL-10"); err != nil || known {
		t.Fatal("the station would not be asked for its counter", known, err)
	}
	if next := send(after, 1); next != 8 {
		t.Fatalf("next counter %d, want 8", next)
	}
}
