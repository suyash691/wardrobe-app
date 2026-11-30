// Package mail sends plain-text email over SMTP. It is optional: with no
// host configured, Enabled is false and callers fall back to admin-driven
// password resets.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"
)

type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	// StartTLS upgrades after connecting (port 587); otherwise port 465
	// implies implicit TLS and anything else is plain (local relays).
	StartTLS bool
}

func (c Config) Enabled() bool { return c.Host != "" && c.From != "" }

type Message struct {
	To      string
	Subject string
	Body    string
}

type Sender interface {
	Send(ctx context.Context, m Message) error
}

type SMTP struct {
	Config
	Timeout time.Duration
	// dial is swapped in tests.
	dial func(ctx context.Context, addr string) (net.Conn, error)
}

func New(c Config) *SMTP {
	return &SMTP{Config: c, Timeout: 15 * time.Second}
}

var ErrDisabled = errors.New("mail not configured")

func (s *SMTP) Send(ctx context.Context, m Message) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return errors.New("mail: header injection")
	}
	addr := net.JoinHostPort(s.Host, fmt.Sprint(s.Port))
	dial := s.dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: s.Timeout}
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	conn, err := dial(ctx, addr)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(s.Timeout))
	if s.Port == 465 {
		conn = tls.Client(conn, &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12})
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return err
	}
	defer c.Close()
	if s.StartTLS {
		if err := c.StartTLS(&tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if s.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(s.From); err != nil {
		return err
	}
	if err := c.Rcpt(m.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nDate: %s\r\n\r\n%s\r\n",
		s.From, m.To, m.Subject, time.Now().UTC().Format(time.RFC1123Z), m.Body)
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
