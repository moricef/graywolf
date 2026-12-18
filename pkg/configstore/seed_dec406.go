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
		return Dec406Config{UDPAddr: DefaultDec406UDPAddr, FreqStartMHz: 406.0, FreqEndMHz: 406.1, Gain: -1}, false, nil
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
	c.ScannerPath = strings.TrimSpace(c.ScannerPath)
	c.Station = strings.TrimSpace(c.Station)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.ID = 0
		return db.Create(&c).Error
	}
	if err != nil {
		return err
	}
	return db.Model(&Dec406Config{}).Where("id = ?", existing.ID).Updates(map[string]any{
		"enabled": c.Enabled, "udp_addr": c.UDPAddr,
		"scanner_enabled": c.ScannerEnabled, "scanner_path": c.ScannerPath,
		"freq_start_mhz": c.FreqStartMHz, "freq_end_mhz": c.FreqEndMHz,
		"gain": c.Gain, "ppm": c.PPM, "station": c.Station,
		"smtp_server": c.SMTPServer, "smtp_user": c.SMTPUser,
		"smtp_password": c.SMTPPassword, "recipients": c.Recipients,
	}).Error
}
