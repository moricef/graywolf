package radioota

import (
	"encoding/hex"
	"strings"
	"time"
)

// GET_STATUS echoes this offset. Only a capable server also places it in
// Written, beyond any possible application size. SERVE still needs opt-in.
const serveReportsV1 uint32 = 0x53525601

// serveRelayV1 asks whether a station can serve the target it relays to.
const serveRelayV1 uint32 = 0x53525602

const (
	// Wait for an answer of the target, as set by the serving station.
	serveReplyTimeout = 20 * time.Second
	// Behind other relays, the serving station listens on the normal profile
	// after one report in four (ServeReports::ORDER_EVERY and MAX_LISTEN_S).
	serveOrderEvery = 4
	maxOrderWindow  = 45 * time.Second
)

// orderWindow is how long the serving station must listen for an order to
// reach it: its report comes here through the relays, the order goes back.
func (e *nativeEngine) orderWindow() time.Duration {
	hops := time.Duration(len(e.chain))
	window := hops*e.normal.airtime(100) + (hops+1)*e.normal.airtime(80) + 6*time.Second
	return max(5*time.Second, min(maxOrderWindow, window.Truncate(time.Second)))
}

func (e *nativeEngine) canWatch() bool {
	// Query only. An older bridge ignores the command and stays on PROFILE 1.
	return e.bridge.command("BRIDGE WATCH?", "BRIDGE WATCH AVAILABLE", time.Second, time.Second) == nil
}

// Reports are signed by the serving station, in its own session. They are
// progress hints. Only WINDOW_FINISH from the target permits activation.
func (server *nativeEngine) report(line string, seq, written, total, repairs uint32) (radioReply, bool) {
	var zero radioReply
	data, ok := strings.CutPrefix(line, "RX ")
	if !ok {
		return zero, false
	}
	raw, err := hex.DecodeString(data)
	if err != nil {
		return zero, false
	}
	if server.relay != "" {
		if raw, err = unwrapRoute(server.routeKey, server.relay, raw); err != nil {
			return zero, false
		}
	}
	r, err := decodeReply(server.key, server.source, server.target, raw)
	if err != nil || r.Nonce != server.nonce || r.Op != opServeStatus || r.Status != 0 || r.Serve == nil || r.Offset <= seq {
		return zero, false
	}
	s := r.Serve
	if s.Total != total || s.Position < written || s.Position > total || (s.Position != total && s.Position%4096 != 0) || s.Repairs < repairs {
		return zero, false
	}
	switch s.State {
	case 1: // SENDING, between committed pages
		if s.Position == total || s.Failure != 0 {
			return zero, false
		}
	case serveDone:
		if s.Position != total || s.Failure != 0 {
			return zero, false
		}
	case serveFailed:
		if s.Failure == 0 {
			return zero, false
		}
	default:
		return zero, false
	}
	return r, true
}

// A failed WATCH transition may leave the physical radio on either profile.
// Re-select the transfer profile before falling back to target ACKs.
func (e *nativeEngine) startWatch(written, total uint32) error {
	if err := e.bridge.command("BRIDGE WATCH", "BRIDGE WATCH OK", 3*time.Second, 500*time.Millisecond); err != nil {
		e.emit("serve_watch_unavailable", nil)
		return e.bridgeProfile(true)
	}
	e.fast = false
	e.watching = true
	e.responseTimeout = e.normalTimeout
	e.emit("serve_watching", map[string]any{"written": written, "total": total})
	return nil
}

// Allow both terminal reports to finish before asking the target to verify.
func (e *nativeEngine) waitForFinalReports() error {
	return e.wait(e.normal.airtime(71) + 3*time.Second + 2*time.Duration(len(e.chain))*e.normal.airtime(100))
}
