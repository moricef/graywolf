package remoteactions

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	RemoteCommandKeyID     = "A"
	remoteCommandDomain    = "LORA-APRS-RC"
	remoteCommandVersion   = byte(1)
	remoteCommandSecretLen = 32
	remoteCommandTagLen    = 12
)

// The shortest envelope uses 26 bytes, leaving 41 command bytes in APRS.
const MaxRemoteCommandLength = 41
const maxRemoteCommandEnvelopeLength = 67

var ErrRemoteCommandTooLong = errors.New("authenticated command exceeds the 67-character APRS message limit")

type RemoteCommandCredential struct {
	ID              uint   `gorm:"primaryKey"`
	Name            string `gorm:"size:64;not null"`
	TargetCall      string `gorm:"size:9;not null;uniqueIndex"`
	SignedTarget    string `gorm:"size:9;not null"`
	SecretBase64URL string `gorm:"column:secret_b64url;size:43;not null"`
	KeyID           string `gorm:"size:1;not null;default:'A'"`
	LastCounter     uint64 `gorm:"not null;default:0"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastUsedAt      *time.Time
}

func (*RemoteCommandCredential) TableName() string { return "remote_command_credentials" }

// RemoteCommandKeyCounter keeps the last counter signed with a key,
// independently of the credential entries that use it. Deleting and
// recreating an entry, renaming it, or pasting the same key again therefore
// resumes above every counter already sent with that key, which the iGate's
// replay window would otherwise silently ignore. KeyHash is the full SHA-256
// of the decoded key, in lowercase hex; the key itself is not stored here.
type RemoteCommandKeyCounter struct {
	KeyHash     string `gorm:"primaryKey;size:64"`
	LastCounter uint64 `gorm:"not null;default:0"`
	UpdatedAt   time.Time
}

func (*RemoteCommandKeyCounter) TableName() string { return "remote_command_key_counters" }

// RemoteCommandKeyHash returns the full SHA-256 of the decoded key, in
// lowercase hex, or "" for an invalid key.
func RemoteCommandKeyHash(secretBase64URL string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(secretBase64URL))
	if err != nil || len(decoded) != remoteCommandSecretLen {
		return ""
	}
	sum := sha256.Sum256(decoded)
	return hex.EncodeToString(sum[:])
}

// keyCounter returns the last counter recorded for a key, 0 if none.
func keyCounter(tx *gorm.DB, secret string) (uint64, error) {
	var row RemoteCommandKeyCounter
	err := tx.Where("key_hash = ?", RemoteCommandKeyHash(secret)).Limit(1).Find(&row).Error
	return row.LastCounter, err
}

// recordKeyCounter raises the recorded counter of a key to at least value.
func recordKeyCounter(tx *gorm.DB, secret string, value uint64, now time.Time) error {
	hash := RemoteCommandKeyHash(secret)
	if hash == "" {
		return errors.New("remoteactions: invalid command key")
	}
	return tx.Exec(`INSERT INTO remote_command_key_counters (key_hash, last_counter, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key_hash) DO UPDATE SET
			last_counter = MAX(remote_command_key_counters.last_counter, excluded.last_counter),
			updated_at = excluded.updated_at`, hash, value, now).Error
}

// KeyFingerprint identifies a 43-character key without revealing it: the
// first 3 bytes of SHA-256 over the 32 decoded key bytes, as 6 lowercase hex
// digits. The LoRa iGate WebUI shows the same value for its installed key, so
// the two sides can be compared. It returns "" for an invalid key.
func KeyFingerprint(secretBase64URL string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(secretBase64URL))
	if err != nil || len(decoded) != remoteCommandSecretLen {
		return ""
	}
	sum := sha256.Sum256(decoded)
	return hex.EncodeToString(sum[:3])
}

func NormalizeRemoteCommandSecret(value string) (string, error) {
	clean := strings.TrimSpace(value)
	if clean == "" {
		return "", errors.New("secret required")
	}
	if strings.Contains(clean, "=") {
		return "", errors.New("secret must use unpadded Base64URL")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(clean)
	if err != nil || len(decoded) != remoteCommandSecretLen {
		return "", errors.New("secret must be 32 bytes encoded as 43 Base64URL characters without padding")
	}
	if base64.RawURLEncoding.EncodeToString(decoded) != clean {
		return "", errors.New("secret is not canonical Base64URL")
	}
	return clean, nil
}

func NormalizeRemoteCommand(command string) (string, error) {
	clean := strings.ToUpper(strings.TrimSpace(command))
	// CFG=<name>,<value>: the setting name is uppercased like every
	// command, but a text value keeps its case and may contain spaces.
	valueStart := len(clean)
	if strings.HasPrefix(clean, "KEY=") {
		// KEY=<slot>,<id>,<A|B>,<part of a Base64URL public key>
		if original := strings.TrimSpace(command); len(original) == len(clean) {
			valueStart = len("KEY=")
			clean = clean[:valueStart] + original[valueStart:]
		}
	} else if strings.HasPrefix(clean, "CFG=") {
		original := strings.TrimSpace(command)
		if comma := strings.IndexByte(clean, ','); comma >= 0 && len(original) == len(clean) {
			valueStart = comma + 1
			clean = clean[:valueStart] + original[valueStart:]
		}
	}
	if len(clean) == 0 || len(clean) > MaxRemoteCommandLength {
		return "", fmt.Errorf("command must contain 1 to %d ASCII characters", MaxRemoteCommandLength)
	}
	if clean[0] < 'A' || clean[0] > 'Z' {
		return "", errors.New("command must start with a letter")
	}
	for i, ch := range clean {
		if ch == ' ' && i >= valueStart {
			continue
		}
		// ':' delimits !RC1 fields; APRS reserves '{', '|', and '~'.
		if ch < '!' || ch > '~' || strings.ContainsRune(":{}|~", ch) {
			return "", errors.New("command must use printable ASCII without spaces, colon, braces, pipe or tilde")
		}
	}
	return clean, nil
}

func formatBase36(value uint64) string {
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if value == 0 {
		return "0"
	}
	var buf [13]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = digits[value%36]
		value /= 36
	}
	return string(buf[i:])
}

func appendLengthString(dst []byte, value string) ([]byte, error) {
	if len(value) > math.MaxUint16 {
		return nil, errors.New("authenticated field exceeds 65535 bytes")
	}
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(value)))
	dst = append(dst, size[:]...)
	dst = append(dst, value...)
	return dst, nil
}

func BuildRemoteCommandEnvelope(secretBase64URL, controller, target string, counter uint64, command string) (string, error) {
	secretText, err := NormalizeRemoteCommandSecret(secretBase64URL)
	if err != nil {
		return "", err
	}
	secret, _ := base64.RawURLEncoding.DecodeString(secretText)
	target, err = NormalizeTargetCall(target)
	if err != nil {
		return "", err
	}
	controller = strings.ToUpper(strings.TrimSpace(controller))
	if controller == "" {
		return "", errors.New("controller callsign required")
	}
	if counter == 0 {
		return "", errors.New("counter must be non-zero")
	}
	command, err = NormalizeRemoteCommand(command)
	if err != nil {
		return "", err
	}

	authenticated := make([]byte, 0, 64)
	authenticated = append(authenticated, remoteCommandDomain...)
	authenticated = append(authenticated, remoteCommandVersion)
	authenticated, err = appendLengthString(authenticated, controller)
	if err != nil {
		return "", err
	}
	authenticated, err = appendLengthString(authenticated, target)
	if err != nil {
		return "", err
	}
	authenticated = append(authenticated, RemoteCommandKeyID...)
	var counterBytes [8]byte
	binary.BigEndian.PutUint64(counterBytes[:], counter)
	authenticated = append(authenticated, counterBytes[:]...)
	authenticated, err = appendLengthString(authenticated, command)
	if err != nil {
		return "", err
	}

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(authenticated)
	tag := base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:remoteCommandTagLen])
	envelope := fmt.Sprintf("!RC1:%s:%s:%s:%s", RemoteCommandKeyID, formatBase36(counter), command, tag)
	if len(envelope) > maxRemoteCommandEnvelopeLength {
		return "", ErrRemoteCommandTooLong
	}
	return envelope, nil
}

type CommandCredentialStore struct {
	db        *gorm.DB
	reserveMu sync.Mutex
}

func NewCommandCredentialStore(db *gorm.DB) *CommandCredentialStore {
	return &CommandCredentialStore{db: db}
}

func (s *CommandCredentialStore) List(ctx context.Context) ([]RemoteCommandCredential, error) {
	var rows []RemoteCommandCredential
	err := s.db.WithContext(ctx).Order("target_call").Find(&rows).Error
	return rows, err
}

func (s *CommandCredentialStore) GetByTarget(ctx context.Context, target string) (*RemoteCommandCredential, error) {
	normalized, err := NormalizeTargetCall(target)
	if err != nil {
		return nil, err
	}
	var row RemoteCommandCredential
	if err := s.db.WithContext(ctx).Where("target_call = ?", normalized).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *CommandCredentialStore) Get(ctx context.Context, id uint) (*RemoteCommandCredential, error) {
	var row RemoteCommandCredential
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *CommandCredentialStore) Create(ctx context.Context, row *RemoteCommandCredential) error {
	if row == nil {
		return errors.New("remoteactions: nil command credential")
	}
	target, err := NormalizeTargetCall(row.TargetCall)
	if err != nil {
		return err
	}
	signedTarget, err := normalizeSignedTarget(row.SignedTarget, target)
	if err != nil {
		return err
	}
	secret, err := NormalizeRemoteCommandSecret(row.SecretBase64URL)
	if err != nil {
		return err
	}
	row.TargetCall = target
	row.SignedTarget = signedTarget
	row.SecretBase64URL = secret
	row.KeyID = RemoteCommandKeyID
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		counter, err := keyCounter(tx, secret)
		if err != nil {
			return err
		}
		row.LastCounter = counter
		return tx.Create(row).Error
	})
}

func (s *CommandCredentialStore) Update(ctx context.Context, row *RemoteCommandCredential, replaceSecret bool) error {
	if row == nil || row.ID == 0 {
		return errors.New("remoteactions: nil command credential or zero id")
	}
	target, err := NormalizeTargetCall(row.TargetCall)
	if err != nil {
		return err
	}
	signedTarget, err := normalizeSignedTarget(row.SignedTarget, target)
	if err != nil {
		return err
	}
	values := map[string]any{"name": row.Name, "target_call": target, "signed_target": signedTarget, "updated_at": time.Now().UTC()}
	if replaceSecret {
		secret, err := NormalizeRemoteCommandSecret(row.SecretBase64URL)
		if err != nil {
			return err
		}
		values["secret_b64url"] = secret
		values["last_used_at"] = nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if replaceSecret {
			var current RemoteCommandCredential
			if err := tx.First(&current, row.ID).Error; err != nil {
				return err
			}
			// Keep the outgoing key's counter on record, then resume the
			// incoming key where it last stopped (0 for a new key).
			if err := recordKeyCounter(tx, current.SecretBase64URL, current.LastCounter, time.Now().UTC()); err != nil {
				return err
			}
			counter, err := keyCounter(tx, values["secret_b64url"].(string))
			if err != nil {
				return err
			}
			if values["secret_b64url"].(string) == current.SecretBase64URL {
				counter = max(counter, current.LastCounter)
			}
			values["last_counter"] = counter
		}
		result := tx.Model(&RemoteCommandCredential{}).Where("id = ?", row.ID).Updates(values)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func normalizeSignedTarget(value, target string) (string, error) {
	if strings.TrimSpace(value) == "" {
		value = target
	}
	normalized, err := NormalizeTargetCall(value)
	if err != nil {
		return "", fmt.Errorf("signed identity: %w", err)
	}
	return normalized, nil
}

func (s *CommandCredentialStore) Delete(ctx context.Context, id uint) error {
	return s.db.WithContext(ctx).Delete(&RemoteCommandCredential{}, id).Error
}

func (s *CommandCredentialStore) ReserveEnvelope(ctx context.Context, target, controller, command string) (string, uint64, error) {
	s.reserveMu.Lock()
	defer s.reserveMu.Unlock()
	target, err := NormalizeTargetCall(target)
	if err != nil {
		return "", 0, err
	}
	command, err = NormalizeRemoteCommand(command)
	if err != nil {
		return "", 0, err
	}
	var reserved RemoteCommandCredential
	var envelope string
	now := time.Now().UTC()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("target_call = ?", target).First(&reserved).Error; err != nil {
			return err
		}
		// Continue above every counter already signed with this key, even
		// from an entry that was since deleted or replaced.
		shared, err := keyCounter(tx, reserved.SecretBase64URL)
		if err != nil {
			return err
		}
		next := max(reserved.LastCounter, shared)
		if next >= uint64(math.MaxInt64) {
			return errors.New("remote command counter exhausted")
		}
		next++
		if err := tx.Model(&RemoteCommandCredential{}).Where("id = ?", reserved.ID).Updates(map[string]any{
			"last_counter": next,
			"last_used_at": now,
			"updated_at":   now,
		}).Error; err != nil {
			return err
		}
		if err := recordKeyCounter(tx, reserved.SecretBase64URL, next, now); err != nil {
			return err
		}
		reserved.LastCounter = next
		// Validate before committing the reservation: rejected input consumes no counter.
		envelope, err = BuildRemoteCommandEnvelope(
			reserved.SecretBase64URL, controller, reserved.SignedTarget, reserved.LastCounter, command,
		)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return envelope, reserved.LastCounter, nil
}
