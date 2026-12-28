// Package mail sends plain-text email over SMTP: Mailpit locally, Brevo's relay in production.
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
)

// ErrDisabled means no SMTP server is configured.
var ErrDisabled = errors.New("mail: sending is not configured")

// Message is one plain-text email.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Mailer sends messages.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// New returns an SMTP mailer for smtpURL (smtp://user:pass@host:port), or a disabled mailer
// when smtpURL is empty. STARTTLS is required; only a local test inbox such as Mailpit may
// opt out with ?tls=off, and then no credentials are allowed.
func New(smtpURL, from string) (Mailer, error) {
	if smtpURL == "" {
		return Disabled{}, nil
	}
	u, err := url.Parse(smtpURL)
	if err != nil || u.Scheme != "smtp" || u.Hostname() == "" || u.Port() == "" {
		return nil, errors.New("mail: SMTP_URL must look like smtp://user:pass@host:port")
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("mail: invalid from address: %w", err)
	}
	s := &SMTP{addr: u.Host, host: u.Hostname(), from: sender, plain: u.Query().Get("tls") == "off"}
	if s.plain && u.User != nil {
		return nil, errors.New("mail: credentials need TLS; remove tls=off or the user and password")
	}
	if u.User != nil {
		pw, _ := u.User.Password()
		s.auth = smtp.PlainAuth("", u.User.Username(), pw, u.Hostname())
	}
	return s, nil
}

// Disabled refuses to send, so callers can tell the user instead of pretending.
type Disabled struct{}

// Send always returns ErrDisabled.
func (Disabled) Send(context.Context, Message) error { return ErrDisabled }

// SMTP sends through one SMTP server, over STARTTLS unless plain was chosen for a local
// test inbox.
type SMTP struct {
	addr, host string
	from       *mail.Address
	auth       smtp.Auth
	plain      bool
}

// Send delivers m, honouring ctx's deadline (20 seconds when ctx has none).
func (s *SMTP) Send(ctx context.Context, m Message) error {
	raw, to, err := s.build(m)
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("mail: connect: %w", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(20 * time.Second)
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mail: hello: %w", err)
	}
	defer c.Close()
	// TLS 1.2 is the floor because third-party SMTP relays do not all offer 1.3 yet; Go
	// negotiates 1.3 whenever the relay supports it.
	if !s.plain {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("mail: server does not offer STARTTLS; refusing to send in clear text")
		}
		if err := c.StartTLS(&tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
	}
	if s.auth != nil {
		if err := c.Auth(s.auth); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(s.from.Address); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("mail: to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		return fmt.Errorf("mail: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: send: %w", err)
	}
	return c.Quit()
}

func (s *SMTP) build(m Message) ([]byte, string, error) {
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return nil, "", fmt.Errorf("mail: invalid recipient: %w", err)
	}
	if strings.ContainsAny(m.Subject, "\r\n") {
		return nil, "", errors.New("mail: subject must be one line")
	}
	var b bytes.Buffer
	domain := s.from.Address[strings.LastIndex(s.from.Address, "@")+1:]
	headers := []string{
		"From: " + s.from.String(),
		"To: " + to.String(),
		"Subject: " + mime.QEncoding.Encode("utf-8", m.Subject),
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"Message-ID: <" + ids.New("msg") + "@" + domain + ">",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
	}
	for _, h := range headers {
		b.WriteString(h + "\r\n")
	}
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write([]byte(strings.ReplaceAll(m.Text, "\n", "\r\n"))); err != nil {
		return nil, "", err
	}
	if err := qp.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), to.Address, nil
}

// Recorder keeps messages in memory instead of sending them. For tests.
type Recorder struct {
	mu   sync.Mutex
	sent []Message
}

// Send records m.
func (r *Recorder) Send(_ context.Context, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, m)
	return nil
}

// Sent returns a copy of every recorded message.
func (r *Recorder) Sent() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.sent...)
}
