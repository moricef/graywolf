package webapi

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
	"github.com/chrissnell/graywolf/pkg/messages"
	"github.com/chrissnell/graywolf/pkg/remoteactions"
)

// Window in which a counter answer can name one of our messages, and in
// which a command refused as stale is sent again.
const (
	counterNonceWindow = 15 * time.Minute
	staleResendWindow  = 10 * time.Minute
)

// counterQueryTimeout bounds the wait for an answer to "?RCC"; tests shorten it.
var counterQueryTimeout = 20 * time.Second

var staleResent sync.Map // outbound message ID -> struct{}: sent again once only

// StartCommandCounterSync follows received messages for iGate counter
// answers ("RCC ..."): it raises the key's counter and, when the answer
// names a command refused as stale, signs that command again with a fresh
// counter and sends it once. A command is never sent again on silence alone.
func (s *Server) StartCommandCounterSync(ctx context.Context) {
	if s.messagesService == nil || s.messagesStore == nil || s.remoteActions == nil {
		return
	}
	events, unsubscribe := s.messagesService.EventHub().Subscribe()
	go func() {
		defer unsubscribe()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.Type != messages.EventMessageReceived || ev.MessageID == 0 {
					continue
				}
				m, err := s.messagesStore.GetByID(ctx, ev.MessageID)
				if err != nil || m.Direction != "in" || !strings.HasPrefix(m.Text, "RCC ") {
					continue
				}
				s.handleCounterAnswer(ctx, m)
			}
		}
	}()
}

func (s *Server) handleCounterAnswer(ctx context.Context, m *configstore.Message) {
	sent, _, err := s.messagesStore.List(ctx, messages.Filter{
		Folder: "sent", ThreadKind: m.ThreadKind, ThreadKey: m.ThreadKey,
		Since: time.Now().UTC().Add(-counterNonceWindow), Newest: true, Limit: 200, // created_at is stored as UTC text
	})
	if err != nil {
		return
	}
	var stale *configstore.Message
	issued := func(nonce string) bool {
		for i := range sent {
			if !strings.EqualFold(sent[i].PeerCall, m.FromCall) {
				continue
			}
			if sent[i].Text == "?RCC "+nonce {
				return true
			}
			if strings.HasPrefix(sent[i].Text, "!RC1:A:"+nonce+":") {
				stale = &sent[i]
				return true
			}
		}
		return false
	}
	// The iGate signs for the controller it answers, with its SSID: the
	// addressee (ToCall). OurCall of a received row holds the base call only.
	answer, err := s.remoteActions.Commands().AcceptCounterAnswer(ctx, m.FromCall, m.ToCall, m.Text, issued)
	if err != nil {
		s.logger.Info("remote command counter answer ignored", "from", m.FromCall, "err", err)
		return
	}
	s.logger.Info("remote command counter resynchronised", "from", m.FromCall, "counter", answer.Counter)
	if stale == nil || time.Since(stale.CreatedAt) > staleResendWindow {
		return
	}
	if _, done := staleResent.LoadOrStore(stale.ID, struct{}{}); done {
		return
	}
	parts := strings.Split(stale.Text, ":")
	if len(parts) != 5 {
		return
	}
	envelope, _, err := s.remoteActions.Commands().ReserveEnvelope(ctx, m.FromCall, stale.OurCall, parts[3])
	if err != nil {
		return
	}
	_, err = s.messagesService.SendMessage(ctx, messages.SendMessageRequest{
		To: m.FromCall, Text: envelope, OurCall: stale.OurCall, ThreadKind: messages.ThreadKindDM, Channel: stale.Channel,
	})
	if err != nil {
		s.logger.Warn("stale remote command not sent again", "to", m.FromCall, "err", err)
	}
}

// syncCounterFirst asks the iGate for its counter when none is on record
// for this key, and waits for the answer for a bounded time. Firmware
// without counter answers stays silent; the command is then signed with the
// counter Graywolf has.
func (s *Server) syncCounterFirst(ctx context.Context, svc MessagesService, target, controller string, channel uint32) {
	commands := s.remoteActions.Commands()
	if known, err := commands.KeyCounterKnown(ctx, target); err != nil || known {
		return
	}
	nonce := remoteactions.NewCounterNonce()
	if _, err := svc.SendMessage(ctx, messages.SendMessageRequest{
		To: target, Text: "?RCC " + nonce, OurCall: controller, ThreadKind: messages.ThreadKindDM, Channel: channel,
	}); err != nil {
		return
	}
	deadline := time.Now().Add(counterQueryTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		if known, err := commands.KeyCounterKnown(ctx, target); err == nil && known {
			return
		}
	}
}
