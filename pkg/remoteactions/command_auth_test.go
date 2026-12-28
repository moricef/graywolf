package remoteactions

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

const publishedRemoteCommandSecret = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

func newCommandCredentialStore(t *testing.T) *CommandCredentialStore {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Exec(`CREATE TABLE remote_command_credentials (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		target_call TEXT NOT NULL UNIQUE,
		signed_target TEXT NOT NULL,
		secret_b64url TEXT NOT NULL,
		key_id TEXT NOT NULL DEFAULT 'A',
		last_counter INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		last_used_at DATETIME
	)`).Error; err != nil {
		t.Fatalf("schema: %v", err)
	}
	if err := db.Exec(`CREATE TABLE remote_command_key_counters (
		key_hash TEXT PRIMARY KEY,
		last_counter INTEGER NOT NULL DEFAULT 0,
		updated_at DATETIME
	)`).Error; err != nil {
		t.Fatalf("schema: %v", err)
	}
	return NewCommandCredentialStore(db)
}

func TestBuildRemoteCommandEnvelopePublishedVector(t *testing.T) {
	got, err := BuildRemoteCommandEnvelope(
		publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-10", 71, "TX=OFF",
	)
	if err != nil {
		t.Fatalf("BuildRemoteCommandEnvelope: %v", err)
	}
	const want = "!RC1:A:1Z:TX=OFF:OLkaJxyKIXBM9SrF"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildRemoteCommandEnvelopeBindsEveryField(t *testing.T) {
	base, err := BuildRemoteCommandEnvelope(
		publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-10", 71, "TX=OFF",
	)
	if err != nil {
		t.Fatal(err)
	}
	variants := []struct {
		controller string
		target     string
		counter    uint64
		command    string
	}{
		{"F4MLV-3", "F4MLV-10", 71, "TX=OFF"},
		{"F4MLV-2", "F4MLV-11", 71, "TX=OFF"},
		{"F4MLV-2", "F4MLV-10", 72, "TX=OFF"},
		{"F4MLV-2", "F4MLV-10", 71, "TX=ON"},
	}
	for _, tc := range variants {
		got, err := BuildRemoteCommandEnvelope(
			publishedRemoteCommandSecret, tc.controller, tc.target, tc.counter, tc.command,
		)
		if err != nil {
			t.Fatal(err)
		}
		if got == base {
			t.Fatalf("variant produced baseline envelope: %+v", tc)
		}
	}
}

func TestNormalizeRemoteCommandSecret(t *testing.T) {
	if got, err := NormalizeRemoteCommandSecret(publishedRemoteCommandSecret); err != nil || got != publishedRemoteCommandSecret {
		t.Fatalf("valid secret: got %q err=%v", got, err)
	}
	for _, bad := range []string{"", "abc=", strings.Repeat("A", 42), strings.Repeat("!", 43)} {
		if _, err := NormalizeRemoteCommandSecret(bad); err == nil {
			t.Fatalf("accepted invalid secret %q", bad)
		}
	}
}

func TestReserveEnvelopePersistsCounterBeforeReturn(t *testing.T) {
	store := newCommandCredentialStore(t)
	if err := store.Create(context.Background(), &RemoteCommandCredential{
		Name: "F4MLV-15 control", TargetCall: "F4MLV-15", SecretBase64URL: publishedRemoteCommandSecret,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	first, counter, err := store.ReserveEnvelope(context.Background(), "F4MLV-15", "F4MLV-2", "TX=OFF")
	if err != nil {
		t.Fatalf("ReserveEnvelope: %v", err)
	}
	if counter != 1 || !strings.HasPrefix(first, "!RC1:A:1:TX=OFF:") {
		t.Fatalf("first envelope=%q counter=%d", first, counter)
	}
	row, err := store.GetByTarget(context.Background(), "F4MLV-15")
	if err != nil {
		t.Fatal(err)
	}
	if row.LastCounter != 1 {
		t.Fatalf("persisted counter=%d, want 1", row.LastCounter)
	}
	second, counter, err := store.ReserveEnvelope(context.Background(), "F4MLV-15", "F4MLV-2", "COMMIT")
	if err != nil {
		t.Fatalf("second reserve: %v", err)
	}
	if counter != 2 || !strings.HasPrefix(second, "!RC1:A:2:COMMIT:") || second == first {
		t.Fatalf("second envelope=%q counter=%d", second, counter)
	}
}

func TestReserveEnvelopeConcurrentCountersAreUnique(t *testing.T) {
	store := newCommandCredentialStore(t)
	if err := store.Create(context.Background(), &RemoteCommandCredential{
		Name: "F4MLV-15 control", TargetCall: "F4MLV-15", SecretBase64URL: publishedRemoteCommandSecret,
	}); err != nil {
		t.Fatal(err)
	}

	const count = 8
	values := make(chan uint64, count)
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, counter, err := store.ReserveEnvelope(context.Background(), "F4MLV-15", "F4MLV-2", "TX=ON")
			if err != nil {
				errs <- err
				return
			}
			values <- counter
		}()
	}
	wg.Wait()
	close(values)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
	}
	seen := map[uint64]bool{}
	for value := range values {
		if seen[value] {
			t.Fatalf("duplicate counter %d", value)
		}
		seen[value] = true
	}
	if len(seen) != count {
		t.Fatalf("got %d counters, want %d", len(seen), count)
	}
}

func TestSignedIdentityDefaultsAndUpdatesPreserveCounter(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	row := &RemoteCommandCredential{Name: "tactical", TargetCall: "burntx", SecretBase64URL: publishedRemoteCommandSecret}
	if err := store.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	if row.TargetCall != "BURNTX" || row.SignedTarget != "BURNTX" {
		t.Fatalf("default identity: %+v", row)
	}
	got, _, err := store.ReserveEnvelope(ctx, "BURNTX", "F4MLV-2", "TX=OFF")
	want, _ := BuildRemoteCommandEnvelope(publishedRemoteCommandSecret, "F4MLV-2", "BURNTX", 1, "TX=OFF")
	if err != nil || got != want {
		t.Fatalf("default signature: %q, %v", got, err)
	}
	if err := store.db.Model(row).Update("last_counter", 70).Error; err != nil {
		t.Fatal(err)
	}
	row.SignedTarget = " f4mlv-10 "
	if err := store.Update(ctx, row, false); err != nil {
		t.Fatal(err)
	}
	got, counter, err := store.ReserveEnvelope(ctx, "BURNTX", "F4MLV-2", "TX=OFF")
	if err != nil || counter != 71 || got != "!RC1:A:1Z:TX=OFF:OLkaJxyKIXBM9SrF" {
		t.Fatalf("signed identity update: envelope=%q counter=%d err=%v", got, counter, err)
	}
	persisted, err := store.GetByTarget(ctx, "BURNTX")
	if err != nil || persisted.SignedTarget != "F4MLV-10" || persisted.LastUsedAt == nil {
		t.Fatalf("stored identity: %+v, %v", persisted, err)
	}
	row.SignedTarget = " "
	if err := store.Update(ctx, row, false); err != nil {
		t.Fatal(err)
	}
	persisted, err = store.Get(ctx, row.ID)
	if err != nil || persisted.SignedTarget != "BURNTX" || persisted.LastCounter != 71 || persisted.LastUsedAt == nil {
		t.Fatalf("empty identity reset counter: %+v, %v", persisted, err)
	}
	row.SecretBase64URL = strings.Repeat("A", 43)
	if err := store.Update(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	persisted, err = store.Get(ctx, row.ID)
	if err != nil || persisted.LastCounter != 0 || persisted.LastUsedAt != nil {
		t.Fatalf("replacement did not reset counter: %+v, %v", persisted, err)
	}
}

func TestSignedIdentityValidation(t *testing.T) {
	store := newCommandCredentialStore(t)
	for _, value := range []string{"F4MLV-100", "F4MLV/10", "TOOLONG-12"} {
		row := &RemoteCommandCredential{Name: "invalid", TargetCall: "BURNTX", SignedTarget: value, SecretBase64URL: publishedRemoteCommandSecret}
		if err := store.Create(context.Background(), row); err == nil {
			t.Fatalf("accepted signed identity %q on create", value)
		}
		row.ID = 1
		if err := store.Update(context.Background(), row, false); err == nil {
			t.Fatalf("accepted signed identity %q on update", value)
		}
	}
}

func TestNormalizeRemoteCommandOpenFormat(t *testing.T) {
	for _, command := range []string{"EM=ON", "EM=OFF", "TX=ON", "TX=OFF", "COMMIT", "OTA=?", "OTA=PROFILE,434550000,250000,8,6,3", "OTA=FAST,30", "OTA=NORMAL", "FUTURE=1.5,-2_3/4+5"} {
		got, err := NormalizeRemoteCommand(" " + strings.ToLower(command) + " ")
		if err != nil || got != command {
			t.Errorf("normalize %q: %q, %v", command, got, err)
		}
	}
	for _, command := range []string{"", " ", "@@#OTA=?", "!RC1:A:1:OTA=?", "OTA=ON:OFF", "OTA={1", "OTA=1}", "OTA=1|2", "OTA=~", "OTA=é", "OTA=O\nN", "OTA=O\x00N", "OTA=O\x7fN", "OTA=FAST 30", strings.Repeat("A", 42)} {
		if _, err := NormalizeRemoteCommand(command); err == nil {
			t.Errorf("accepted invalid command %q", command)
		}
	}
}

func TestRemoteCommandEnvelopeLengthAndReservationRollback(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	row := &RemoteCommandCredential{TargetCall: "GENATX", SignedTarget: "F4MLV-15", SecretBase64URL: publishedRemoteCommandSecret}
	if err := store.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	command := strings.Repeat("A", 41)
	body, counter, err := store.ReserveEnvelope(ctx, "GENATX", "F4MLV-2", command)
	if err != nil || len(body) != 67 || counter != 1 {
		t.Fatalf("boundary: %q %d %v", body, counter, err)
	}
	if err := store.db.Model(row).Update("last_counter", 35).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReserveEnvelope(ctx, "GENATX", "F4MLV-2", command); err != ErrRemoteCommandTooLong {
		t.Fatalf("counter expansion accepted: %v", err)
	}
	persisted, err := store.Get(ctx, row.ID)
	if err != nil || persisted.LastCounter != 35 {
		t.Fatalf("rejected input consumed counter: %+v %v", persisted, err)
	}
	body, counter, err = store.ReserveEnvelope(ctx, "GENATX", "F4MLV-2", command[:40])
	if err != nil || len(body) != 67 || counter != 36 {
		t.Fatalf("expanded boundary: %q %d %v", body, counter, err)
	}
	if _, err := BuildRemoteCommandEnvelope(publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-15", ^uint64(0), strings.Repeat("A", 29)); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRemoteCommandEnvelope(publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-15", ^uint64(0), strings.Repeat("A", 30)); err != ErrRemoteCommandTooLong {
		t.Fatalf("max counter length: %v", err)
	}
}

func reserveCounter(t *testing.T, store *CommandCredentialStore, target string) uint64 {
	t.Helper()
	_, counter, err := store.ReserveEnvelope(context.Background(), target, "F4MLV-2", "RXT=?")
	if err != nil {
		t.Fatalf("reserve %s: %v", target, err)
	}
	return counter
}

// A recreated entry, or one renamed to a new RF recipient, must continue the
// key's counter: the iGate silently ignores counters it already accepted.
func TestKeyCounterSurvivesRecreatedEntry(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	first := &RemoteCommandCredential{Name: "old", TargetCall: "ONIONX", SignedTarget: "N7UV-5", SecretBase64URL: publishedRemoteCommandSecret}
	if err := store.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	for want := uint64(1); want <= 3; want++ {
		if got := reserveCounter(t, store, "ONIONX"); got != want {
			t.Fatalf("counter %d, want %d", got, want)
		}
	}
	if err := store.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second := &RemoteCommandCredential{Name: "new", TargetCall: "ONIONP", SignedTarget: "N7UV-5", SecretBase64URL: " " + publishedRemoteCommandSecret}
	if err := store.Create(ctx, second); err != nil {
		t.Fatal(err)
	}
	if second.LastCounter != 3 {
		t.Fatalf("recreated entry starts at %d, want 3", second.LastCounter)
	}
	if got := reserveCounter(t, store, "ONIONP"); got != 4 {
		t.Fatalf("recreated entry signs %d, want 4", got)
	}
}

// A spare board shares its key with the deployed board; both entries draw
// from one increasing sequence.
func TestKeyCounterSharedBetweenEntries(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	for _, target := range []string{"SOMTNP", "SPARE"} {
		if err := store.Create(ctx, &RemoteCommandCredential{Name: target, TargetCall: target, SignedTarget: "N7UV-2", SecretBase64URL: publishedRemoteCommandSecret}); err != nil {
			t.Fatal(err)
		}
	}
	got := []uint64{reserveCounter(t, store, "SPARE"), reserveCounter(t, store, "SPARE"), reserveCounter(t, store, "SOMTNP"), reserveCounter(t, store, "SPARE")}
	for i, want := range []uint64{1, 2, 3, 4} {
		if got[i] != want {
			t.Fatalf("sequence %v, want 1 2 3 4", got)
		}
	}
}

// Pasting the same key again keeps the counter; another key starts from its
// own record, and returning to the first key resumes above its last value.
func TestKeyCounterAcrossSecretReplacement(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	other := strings.Repeat("B", 42) + "A"
	row := &RemoteCommandCredential{Name: "board", TargetCall: "BALEST", SignedTarget: "F4MLV-16", SecretBase64URL: publishedRemoteCommandSecret}
	if err := store.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	reserveCounter(t, store, "BALEST")
	reserveCounter(t, store, "BALEST")
	if err := store.Update(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	if got := reserveCounter(t, store, "BALEST"); got != 3 {
		t.Fatalf("same key pasted again signs %d, want 3", got)
	}
	row.SecretBase64URL = other
	if err := store.Update(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	if got := reserveCounter(t, store, "BALEST"); got != 1 {
		t.Fatalf("new key signs %d, want 1", got)
	}
	row.SecretBase64URL = publishedRemoteCommandSecret
	if err := store.Update(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	if got := reserveCounter(t, store, "BALEST"); got != 4 {
		t.Fatalf("first key again signs %d, want 4", got)
	}
}

func TestNormalizeRemoteCommandConfigValueKeepsCase(t *testing.T) {
	cases := map[string]string{
		"cfg=beacon.comment,Le Carla Bayle": "CFG=BEACON.COMMENT,Le Carla Bayle",
		"cfg=lora.txformat,?":               "CFG=LORA.TXFORMAT,?",
		"CFG=CONFIRM":                       "CFG=CONFIRM",
		"test=burst,5,10,30":                "TEST=BURST,5,10,30",
		"test=burst,9,1,200,433775,500,5":   "TEST=BURST,9,1,200,433775,500,5",
		"TEST=?":                            "TEST=?",
		"key=1,7,A,abcDEF_-xyz0123456789Qw": "KEY=1,7,A,abcDEF_-xyz0123456789Qw",
	}
	for in, want := range cases {
		got, err := NormalizeRemoteCommand(in)
		if err != nil || got != want {
			t.Errorf("NormalizeRemoteCommand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"CFG=BEACON COMMENT,x", "TX=ON X", "CFG=BEACON.COMMENT,a:b", "CFG=BEACON.COMMENT,a{b"} {
		if _, err := NormalizeRemoteCommand(bad); err == nil {
			t.Errorf("NormalizeRemoteCommand(%q) accepted", bad)
		}
	}
}
