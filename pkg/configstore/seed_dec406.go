package configstore

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// DefaultDec406UDPAddr is where dec406_scan sends its events by default.
const DefaultDec406UDPAddr = "127.0.0.1:4060"

// GetDec406Config returns the 406 MHz settings; found is false when they
// were never saved (then the module is off, on the default address).
func (s *Store) GetDec406Config(ctx context.Context) (c Dec406Config, found bool, err error) {
	err = s.db.WithContext(ctx).Order("id").First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Dec406Config{UDPAddr: DefaultDec406UDPAddr}, false, nil
	}
	if c.UDPAddr == "" {
		c.UDPAddr = DefaultDec406UDPAddr
	}
	return c, err == nil, err
}

func (s *Store) SaveDec406Config(ctx context.Context, c Dec406Config) error {
	c.UDPAddr = strings.TrimSpace(c.UDPAddr)
	if c.UDPAddr == "" {
		c.UDPAddr = DefaultDec406UDPAddr
	}
	db := s.db.WithContext(ctx)
	var existing Dec406Config
	err := db.Order("id").First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&Dec406Config{Enabled: c.Enabled, UDPAddr: c.UDPAddr}).Error
	}
	if err != nil {
		return err
	}
	return db.Model(&Dec406Config{}).Where("id = ?", existing.ID).
		Updates(map[string]any{"enabled": c.Enabled, "udp_addr": c.UDPAddr}).Error
}
