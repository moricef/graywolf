package configstore

import (
	"context"
	"testing"
)

func TestDec406ConfigSaveTwice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	c := Dec406Config{Enabled: true, ScannerEnabled: true, ScannerPath: "/x/dec406_scan",
		FreqStartMHz: 431.9, FreqEndMHz: 432.0, Gain: 20, PPM: 3, Station: "s"}
	for i := 0; i < 2; i++ { // the second save updates the existing row
		if err := s.SaveDec406Config(ctx, c); err != nil {
			t.Fatal(err)
		}
		c.FreqEndMHz = 432.05
	}
	got, found, err := s.GetDec406Config(ctx)
	if err != nil || !found || got.FreqEndMHz != 432.05 || got.Gain != 20 || got.UDPAddr != DefaultDec406UDPAddr {
		t.Fatalf("%+v found=%v err=%v", got, found, err)
	}
}
