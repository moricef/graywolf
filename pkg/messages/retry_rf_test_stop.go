package messages

import (
	"context"
	"regexp"
	"strconv"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

// A CA2RXU iGate running a transmission test alternates bursts, during which
// it hears nothing, and silences. A TEST=STOP lost to a burst must not be
// repeated a whole number of cycles later: it would meet a burst again, as
// the usual 30 s does with the default 5 s + 10 s cycle.
var (
	rfTestStopText  = regexp.MustCompile(`^!RC1:[^:]+:[^:]+:TEST=STOP:`)
	rfTestBurstText = regexp.MustCompile(`^!RC1:[^:]+:[^:]+:TEST=BURST(?:,(\d{1,3}),(\d{1,3}),\d{1,3}(?:,\d{1,7},\d{1,3},\d{1,2})?)?:`)
)

func isRFTestStop(text string) bool { return rfTestStopText.MatchString(text) }

// rfTestStopDelay is one and a half cycles of the last test requested from
// the same station, so that the repeat falls half a cycle later than the
// lost command, without jitter.
func (r *RetryManager) rfTestStopDelay(ctx context.Context, row *configstore.Message) time.Duration {
	on, off := 5, 10
	if text, err := r.cfg.Store.lastRFTestBurst(ctx, row); err == nil {
		if m := rfTestBurstText.FindStringSubmatch(text); m != nil && m[1] != "" {
			on, _ = strconv.Atoi(m[1])
			off, _ = strconv.Atoi(m[2])
		}
	}
	delay := time.Duration(on+off) * 1500 * time.Millisecond
	// Room for the acknowledgement of a relayed command; the test itself
	// lasts 300 s at most.
	return min(max(delay, 15*time.Second), 60*time.Second)
}

// lastRFTestBurst returns the text of the last TEST=BURST sent to the same
// station before row, or "".
func (s *Store) lastRFTestBurst(ctx context.Context, row *configstore.Message) (string, error) {
	var m configstore.Message
	err := s.db.WithContext(ctx).
		Where("direction = ? AND thread_kind = ? AND thread_key = ? AND id < ? AND text LIKE ?",
			row.Direction, row.ThreadKind, row.ThreadKey, row.ID, "!RC1:%:TEST=BURST%").
		Order("id DESC").Limit(1).Find(&m).Error
	return m.Text, err
}
