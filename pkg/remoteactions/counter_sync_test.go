package remoteactions

import (
	"context"
	"strings"
	"testing"
)

// Vector computed independently (Python hmac) from the firmware layout.
const counterAnswerVector = "RCC YA 0K7Q2XZA 7tl-M7__btW4S6kv"

func TestVerifyCounterAnswerVector(t *testing.T) {
	got, ok := VerifyCounterAnswer(publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-16", counterAnswerVector)
	if !ok || got.Counter != 1234 || got.Nonce != "0K7Q2XZA" {
		t.Fatalf("%+v %v", got, ok)
	}
	// As received over the air, with the iGate's answer marker.
	if got, ok := VerifyCounterAnswer(publishedRemoteCommandSecret, "F4MLV-2", "F4MLV-16", counterAnswerVector+" *ej*"); !ok || got.Counter != 1234 {
		t.Fatalf("answer with marker: %+v %v", got, ok)
	}
	for _, bad := range []struct{ controller, target, text string }{
		{"F4MLV-3", "F4MLV-16", counterAnswerVector},
		{"F4MLV-2", "F4MLV-15", counterAnswerVector},
		{"F4MLV-2", "F4MLV-16", "RCC YB 0K7Q2XZA 7tl-M7__btW4S6kv"},
		{"F4MLV-2", "F4MLV-16", "RCC YA 0K7Q2XZB 7tl-M7__btW4S6kv"},
		{"F4MLV-2", "F4MLV-16", "RCC 0YA 0K7Q2XZA 7tl-M7__btW4S6kv"},
	} {
		if _, ok := VerifyCounterAnswer(publishedRemoteCommandSecret, bad.controller, bad.target, bad.text); ok {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestAcceptCounterAnswerNeedsOurNonceAndOnlyRaises(t *testing.T) {
	ctx := context.Background()
	store := newCommandCredentialStore(t)
	row := &RemoteCommandCredential{Name: "b", TargetCall: "BALEST", SignedTarget: "F4MLV-16", SecretBase64URL: publishedRemoteCommandSecret}
	if err := store.Create(ctx, row); err != nil {
		t.Fatal(err)
	}
	if known, _ := store.KeyCounterKnown(ctx, "BALEST"); known {
		t.Fatal("new key already known")
	}
	if _, err := store.AcceptCounterAnswer(ctx, "BALEST", "F4MLV-2", counterAnswerVector, func(string) bool { return false }); err == nil {
		t.Fatal("answer to a nonce we never sent was accepted")
	}
	if _, err := store.AcceptCounterAnswer(ctx, "BALEST", "F4MLV-2", counterAnswerVector, func(n string) bool { return n == "0K7Q2XZA" }); err != nil {
		t.Fatal(err)
	}
	if known, _ := store.KeyCounterKnown(ctx, "BALEST"); !known {
		t.Fatal("counter not recorded")
	}
	if got := reserveCounter(t, store, "BALEST"); got != 1235 {
		t.Fatalf("signs %d after answer 1234, want 1235", got)
	}
	// An old genuine answer never lowers the counter.
	if _, err := store.AcceptCounterAnswer(ctx, "BALEST", "F4MLV-2", counterAnswerVector, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if got := reserveCounter(t, store, "BALEST"); got != 1236 {
		t.Fatalf("signs %d, want 1236", got)
	}
}

func TestCounterNonceFormat(t *testing.T) {
	n := NewCounterNonce()
	if len(n) != 8 || strings.Trim(n, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		t.Fatal(n)
	}
}
