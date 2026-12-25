// Package email is the adapter that delivers messages through an SMTP
// server.
package email

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// ClientConfig holds the settings for sending email through an SMTP server.
type ClientConfig struct {
	Host     string // for example smtp.gmail.com
	Port     int    // 587 (STARTTLS) or 465 (TLS from the start)
	User     string
	Password string
	From     string // sender address; empty means User
	To       []string
}

// Client sends plain-text email through an SMTP server.
type Client struct{ ClientConfig }

// NewClient returns the email adapter.
func NewClient(cfg ClientConfig) *Client { return &Client{ClientConfig: cfg} }

// Validate reports what is missing.
func (m *Client) Validate() error {
	var missing []string
	if m.Host == "" {
		missing = append(missing, "SMTP_HOST")
	}
	if m.User == "" {
		missing = append(missing, "SMTP_USER")
	}
	if m.Password == "" {
		missing = append(missing, "SMTP_PASSWORD")
	}
	if len(m.To) == 0 {
		missing = append(missing, "EMAIL_TO")
	}
	if len(missing) > 0 {
		return fmt.Errorf("email is not set up: %s missing", strings.Join(missing, ", "))
	}
	return nil
}

// Message returns the full email text with headers.
func (m *Client) Message(subject, body string, at time.Time) []byte {
	from := m.From
	if from == "" {
		from = m.User
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(m.To, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", at.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(&b)
	w.Write([]byte(strings.ReplaceAll(body, "\n", "\r\n")))
	w.Close()
	return b.Bytes()
}

// Send delivers the email. The connection is always encrypted, and the
// password is sent only after encryption is on.
func (m *Client) Send(subject, body string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	from := m.From
	if from == "" {
		from = m.User
	}
	addr := net.JoinHostPort(m.Host, fmt.Sprint(m.Port))
	tlsConfig := &tls.Config{ServerName: m.Host}
	dialer := &net.Dialer{Timeout: 20 * time.Second}

	var conn net.Conn
	var err error
	if m.Port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsConfig)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp greeting from %s: %w", addr, err)
	}
	defer c.Close()
	if m.Port != 465 {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the mail server does not offer encryption (STARTTLS); refusing to send the password")
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("start encryption: %w", err)
		}
	}
	if err := c.Auth(smtp.PlainAuth("", m.User, m.Password, m.Host)); err != nil {
		return fmt.Errorf("mail login failed: %w", err)
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("sender %s refused: %w", from, err)
	}
	for _, to := range m.To {
		if err := c.Rcpt(to); err != nil {
			return fmt.Errorf("recipient refused: %w", err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(m.Message(subject, body, time.Now())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("the mail server rejected the message: %w", err)
	}
	return c.Quit()
}
