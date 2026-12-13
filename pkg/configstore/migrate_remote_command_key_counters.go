package configstore

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"gorm.io/gorm"
)

// commandKeyHash matches remoteactions.RemoteCommandKeyHash (that package
// imports configstore, so it cannot be imported here).
func commandKeyHash(secret string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(secret))
	if err != nil || len(decoded) != 32 {
		return ""
	}
	sum := sha256.Sum256(decoded)
	return hex.EncodeToString(sum[:])
}

// migrateRemoteCommandKeyCounters keeps the last signed counter per command
// key, apart from the credential entries, and seeds it from the existing
// entries so that recreating one of them never restarts its counter.
func migrateRemoteCommandKeyCounters(tx *gorm.DB) error {
	if err := tx.Exec(`CREATE TABLE IF NOT EXISTS remote_command_key_counters (
		key_hash TEXT PRIMARY KEY,
		last_counter INTEGER NOT NULL DEFAULT 0,
		updated_at DATETIME
	)`).Error; err != nil {
		return err
	}
	var rows []struct {
		Secret      string `gorm:"column:secret_b64url"`
		LastCounter uint64
	}
	if err := tx.Raw(`SELECT secret_b64url, last_counter FROM remote_command_credentials`).Scan(&rows).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, row := range rows {
		hash := commandKeyHash(row.Secret)
		if hash == "" {
			continue
		}
		if err := tx.Exec(`INSERT INTO remote_command_key_counters (key_hash, last_counter, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key_hash) DO UPDATE SET last_counter = MAX(remote_command_key_counters.last_counter, excluded.last_counter)`,
			hash, row.LastCounter, now).Error; err != nil {
			return err
		}
	}
	return nil
}
