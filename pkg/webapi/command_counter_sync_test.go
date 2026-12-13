package webapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/messages"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

type sentOnlyStore struct {
	MessagesStore
	sent []configstore.Message
}

func (s *sentOnlyStore) List(context.Context, messages.Filter) ([]configstore.Message, string, error) {
	return s.sent, "", nil
}

func testCounterAnswer(t *testing.T, controller, target, nonce string, counter uint64) string {
	t.Helper()
	key, _ := base64.RawURLEncoding.DecodeString(testRemoteCommandSecret)
	field := func(b []byte, v string) []byte { return append(binary.BigEndian.AppendUint16(b, uint16(len(v))), v...) }
	data := append([]byte("LORA-APRS-RCC"), 1)
	data = field(field(field(data, controller), target), nonce)
	data = binary.BigEndian.AppendUint64(data, counter)
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return "RCC " + strings.ToUpper(strconv.FormatUint(counter, 36)) + " " + nonce + " " + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:12])
}

// A command refused as stale is signed again above the iGate's counter and
// sent once; an answer to a nonce we never used changes nothing.
func TestStaleCommandSentAgainOnceAfterCounterAnswer(t *testing.T) {
	var sent []messages.SendMessageRequest
	srv, mux := newRemoteCommandTestServer(t, func(_ context.Context, req messages.SendMessageRequest) (*configstore.Message, error) {
		sent = append(sent, req)
		return &configstore.Message{ID: uint64(len(sent)), Direction: "out", Text: req.Text}, nil
	})
	createTestCommandCredential(t, mux)
	stale, err := remoteactions.BuildRemoteCommandEnvelope(testRemoteCommandSecret, "F4MLV-2", "F4MLV-15", 1, "TX=OFF")
	if err != nil {
		t.Fatal(err)
	}
	srv.messagesStore = &sentOnlyStore{sent: []configstore.Message{{
		ID: 7, Direction: "out", OurCall: "F4MLV-2", PeerCall: "F4MLV-15", Text: stale, CreatedAt: time.Now().Add(-time.Minute), Channel: 1,
	}}}
	answer := func(nonce string) *configstore.Message {
		// As stored for a received message: OurCall is the base call.
		return &configstore.Message{Direction: "in", FromCall: "F4MLV-15", ToCall: "F4MLV-2", OurCall: "F4MLV", ThreadKind: "dm", ThreadKey: "F4MLV-15",
			Text: testCounterAnswer(t, "F4MLV-2", "F4MLV-15", nonce, 500)}
	}
	ctx := context.Background()
	srv.handleCounterAnswer(ctx, answer("2"))
	if len(sent) != 0 {
		t.Fatal("answer to an unknown nonce triggered a send")
	}
	srv.handleCounterAnswer(ctx, answer("1"))
	srv.handleCounterAnswer(ctx, answer("1"))
	want, _ := remoteactions.BuildRemoteCommandEnvelope(testRemoteCommandSecret, "F4MLV-2", "F4MLV-15", 501, "TX=OFF")
	if len(sent) != 1 || sent[0].Text != want || sent[0].To != "F4MLV-15" || sent[0].Channel != 1 {
		t.Fatalf("resent %+v, want one %q", sent, want)
	}
}
