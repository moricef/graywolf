package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"github.com/chrissnell/graywolf/pkg/configstore"
)

const dec406MailTimeout = 30 * time.Second

// dec406AlertRequest is an alert event with status "requested": the decoder
// (dec406_scan --alert-delivery json) decided to alert and leaves the mail
// to graywolf.
type dec406AlertRequest struct {
	Event      string   `json:"event"`
	Status     string   `json:"status"`
	StationID  *string  `json:"station_id"`
	SessionID  string   `json:"session_id"`
	AlertID    int64    `json:"alert_id"`
	Generation *string  `json:"generation"`
	HexID      *string  `json:"hex_id"`
	Frequency  *float64 `json:"frequency_hz"`
	TestMode   bool     `json:"test_mode"`
	Subject    string   `json:"subject"`
	Body       string   `json:"body"`
}

// dec406Mailer sends the mails the decoder asks for, and stores the outcome
// as an alert event (sent or failed) so the pages show it like before.
type dec406Mailer struct {
	app  *App
	m    *dec406Module
	boot string

	mu  sync.Mutex
	seq map[string]int64 // per decoder session: sequence of the outcome events
}

func (a *App) startDec406Mailer(ctx context.Context) {
	m := a.dec406
	ml := &dec406Mailer{app: a, m: m, boot: fmt.Sprint(time.Now().Unix()), seq: map[string]int64{}}
	ch := m.broker.Subscribe()
	go func() {
		defer m.broker.Unsubscribe(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-ch:
				if !ok {
					return
				}
				var r dec406AlertRequest
				if json.Unmarshal(raw, &r) != nil || r.Event != "alert" || r.Status != "requested" {
					continue
				}
				// off the event loop: a slow SMTP server must not hold back
				// the live stream
				go ml.send(ctx, r)
			}
		}
	}()
}

func (ml *dec406Mailer) send(ctx context.Context, r dec406AlertRequest) {
	c, _, err := ml.app.store.GetDec406Config(ctx)
	if err == nil {
		err = sendDec406Mail(c, r.Subject, r.Body)
	}
	status, code, msg := "sent", 0, ""
	if err != nil {
		status, code, msg = "failed", 1, err.Error()
		ml.app.logger.Warn("dec406 alert mail", "hex", deref(r.HexID), "err", err)
	} else {
		ml.app.logger.Info("dec406 alert mail sent", "hex", deref(r.HexID), "to", c.Recipients)
	}
	ml.record(r, status, code, msg)
}

// record stores the outcome under the decoder's station, in a session of its
// own, so it never collides with the decoder's sequence numbers.
func (ml *dec406Mailer) record(r dec406AlertRequest, status string, code int, msg string) {
	session := "mail-" + ml.boot + "-" + r.SessionID
	ml.mu.Lock()
	ml.seq[session]++
	seq := ml.seq[session]
	ml.mu.Unlock()
	ev := map[string]any{
		"schema_version": 1, "event": "alert", "decoder_version": "graywolf",
		"station_id": r.StationID, "session_id": session, "sequence": seq,
		"time":     time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"alert_id": r.AlertID, "generation": r.Generation, "hex_id": r.HexID,
		"frequency_hz": r.Frequency, "test_mode": r.TestMode,
		"status": status, "exit_code": code,
	}
	if msg != "" {
		ev["error"] = msg
	}
	line, _ := json.Marshal(ev)
	if _, err := ml.m.store.Ingest(line); err != nil {
		ml.app.logger.Warn("dec406 alert mail outcome", "err", err)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// sendDec406Mail sends one plain-text mail with the 406 MHz settings: TLS
// from the start on port 465, STARTTLS otherwise when the server offers it
// (required before a password is sent, except to localhost).
func sendDec406Mail(c configstore.Dec406Config, subject, body string) error {
	if c.SMTPServer == "" {
		return fmt.Errorf("no SMTP server set (Settings › 406 MHz › Alert mails)")
	}
	var to []string
	for _, r := range strings.Split(c.Recipients, ",") {
		if r = strings.TrimSpace(r); r != "" {
			to = append(to, r)
		}
	}
	if len(to) == 0 {
		return fmt.Errorf("no recipient set")
	}
	host, port, err := net.SplitHostPort(c.SMTPServer)
	if err != nil {
		return fmt.Errorf("SMTP server %q: %w", c.SMTPServer, err)
	}
	from := c.SMTPUser
	if from == "" {
		from = "graywolf@" + host
	}

	var conn net.Conn
	dialer := &net.Dialer{Timeout: dec406MailTimeout}
	if port == "465" {
		conn, err = tls.DialWithDialer(dialer, "tcp", c.SMTPServer, &tls.Config{ServerName: host})
	} else {
		conn, err = dialer.Dial("tcp", c.SMTPServer)
	}
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(dec406MailTimeout))
	cl, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer cl.Close()
	if ok, _ := cl.Extension("STARTTLS"); ok && port != "465" {
		if err := cl.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if c.SMTPUser != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.SMTPUser, c.SMTPPassword, host)); err != nil {
			return err
		}
	}
	if err := cl.Mail(from); err != nil {
		return err
	}
	for _, r := range to {
		if err := cl.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n",
		from, strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z))
	msg.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	if _, err := w.Write(msg.Bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}
