package remoteactions

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Counter resynchronisation with an iGate. When Graywolf has no counter on
// record for a key (new key, or its database was lost), it sends the unsigned
// query "?RCC <nonce>"; an iGate holding the key answers, to its authorised
// controller only, "RCC <highest accepted counter> <nonce> <tag>". An iGate
// that refuses a command older than its replay window gives the same answer
// on its own, with the refused counter as nonce: that command was not run.
// The tag is HMAC-SHA256 under the command key over the domain
// "LORA-APRS-RCC", version 1, then controller, iGate identity and nonce as
// length-prefixed strings and the counter as 8 big-endian bytes, truncated to
// 12 bytes and Base64URL-encoded like the command tags.

const counterDomain = "LORA-APRS-RCC"

// CounterAnswer is a verified iGate counter answer.
type CounterAnswer struct {
	Counter uint64
	Nonce   string
}

// NewCounterNonce returns a fresh nonce for "?RCC <nonce>": 8 base-36 digits.
func NewCounterNonce() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	n := formatBase36(binary.BigEndian.Uint64(b[:]) % 2821109907456) // 36^8
	return strings.Repeat("0", 8-len(n)) + n
}

func counterTag(secret []byte, controller, target, nonce string, counter uint64) string {
	data := append([]byte(counterDomain), 1)
	data, _ = appendLengthString(data, controller)
	data, _ = appendLengthString(data, target)
	data, _ = appendLengthString(data, nonce)
	data = binary.BigEndian.AppendUint64(data, counter)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:remoteCommandTagLen])
}

// VerifyCounterAnswer checks "RCC <counter> <nonce> <tag>" from the iGate
// whose signed identity is target, addressed to controller.
func VerifyCounterAnswer(secretBase64URL, controller, target, text string) (CounterAnswer, bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	// iGate answers end with a " *xy*" marker that keeps identical answers
	// distinct; it is not part of the authenticated text.
	if n := len(fields); n == 5 && len(fields[4]) == 4 && fields[4][0] == '*' && fields[4][3] == '*' {
		fields = fields[:4]
	}
	if len(fields) != 4 || fields[0] != "RCC" || len(fields[1]) > 13 || len(fields[2]) == 0 || len(fields[2]) > 13 || len(fields[3]) != 16 {
		return CounterAnswer{}, false
	}
	counter, err := strconv.ParseUint(fields[1], 36, 64)
	if err != nil || formatBase36(counter) != fields[1] || strings.ToUpper(fields[2]) != fields[2] {
		return CounterAnswer{}, false
	}
	secret, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(secretBase64URL))
	if err != nil || len(secret) != remoteCommandSecretLen {
		return CounterAnswer{}, false
	}
	want := counterTag(secret, strings.ToUpper(controller), strings.ToUpper(target), fields[2], counter)
	if !hmac.Equal([]byte(want), []byte(fields[3])) {
		return CounterAnswer{}, false
	}
	return CounterAnswer{Counter: counter, Nonce: fields[2]}, true
}

// KeyCounterKnown reports whether a counter is on record for the key of the
// entry addressed as target.
func (s *CommandCredentialStore) KeyCounterKnown(ctx context.Context, target string) (bool, error) {
	row, err := s.GetByTarget(ctx, target)
	if err != nil {
		return false, err
	}
	var count int64
	err = s.db.WithContext(ctx).Model(&RemoteCommandKeyCounter{}).Where("key_hash = ?", RemoteCommandKeyHash(row.SecretBase64URL)).Count(&count).Error
	return count > 0, err
}

// AcceptCounterAnswer verifies an answer received from the iGate addressed
// as from, accepts it only when nonceIssued confirms the nonce was ours, and
// raises the key's counter to the reported value. The counter only ever
// rises: an answer reporting less changes nothing.
func (s *CommandCredentialStore) AcceptCounterAnswer(ctx context.Context, from, controller, text string, nonceIssued func(nonce string) bool) (CounterAnswer, error) {
	row, err := s.GetByTarget(ctx, from)
	if err != nil {
		return CounterAnswer{}, err
	}
	answer, ok := VerifyCounterAnswer(row.SecretBase64URL, controller, row.SignedTarget, text)
	if !ok {
		return CounterAnswer{}, errors.New("counter answer not authentic")
	}
	if !nonceIssued(answer.Nonce) {
		return CounterAnswer{}, errors.New("counter answer for a nonce this controller did not send")
	}
	s.reserveMu.Lock()
	defer s.reserveMu.Unlock()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return recordKeyCounter(tx, row.SecretBase64URL, answer.Counter, time.Now().UTC())
	})
	return answer, err
}
