package remoteactions

import (
	"context"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ResyncRestoredCounters prepares the command counters of a configuration
// database about to be restored. Commands may have been signed since that
// backup, on this computer or on another one, and an iGate silently ignores a
// counter it has already seen. Each key keeps the highest counter known here
// or in the backup, then loses its "on record" entry: Graywolf asks the
// station for its counter ("?RCC") before the next signed command.
func (s *CommandCredentialStore) ResyncRestoredCounters(ctx context.Context, restoredPath string) error {
	db, err := gorm.Open(sqlite.Open(restoredPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	raw, err := db.DB()
	if err != nil {
		return err
	}
	defer raw.Close()
	// A backup older than these tables is upgraded when it is first opened.
	for _, table := range []string{"remote_command_credentials", "remote_command_key_counters"} {
		if !db.Migrator().HasTable(table) {
			return nil
		}
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []RemoteCommandCredential
		if err := tx.Select("id", "secret_b64url", "last_counter").Find(&rows).Error; err != nil {
			return err
		}
		highest := map[string]uint64{}
		for _, row := range rows {
			hash := RemoteCommandKeyHash(row.SecretBase64URL)
			saved, err := keyCounter(tx, row.SecretBase64URL)
			if err != nil {
				return err
			}
			here, err := s.highestCounter(ctx, row.SecretBase64URL)
			if err != nil {
				return err
			}
			highest[hash] = max(highest[hash], row.LastCounter, saved, here)
		}
		for _, row := range rows {
			hash := RemoteCommandKeyHash(row.SecretBase64URL)
			if err := tx.Model(&RemoteCommandCredential{}).Where("id = ?", row.ID).Update("last_counter", highest[hash]).Error; err != nil {
				return err
			}
			if err := tx.Where("key_hash = ?", hash).Delete(&RemoteCommandKeyCounter{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// highestCounter returns the last counter this Graywolf signed with a key.
func (s *CommandCredentialStore) highestCounter(ctx context.Context, secret string) (uint64, error) {
	db := s.db.WithContext(ctx)
	counter, err := keyCounter(db, secret)
	if err != nil {
		return 0, err
	}
	var row RemoteCommandCredential
	err = db.Where("secret_b64url = ?", secret).Order("last_counter DESC").Limit(1).Find(&row).Error
	return max(counter, row.LastCounter), err
}
