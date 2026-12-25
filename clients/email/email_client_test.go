package email

import (
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestMessageIsAValidEmail(t *testing.T) {
	m := NewClient(ClientConfig{User: "bot@example.com", To: []string{"a@example.com", "b@example.com"}})
	long := strings.Repeat("word ", 400) // one line far past the 998 character limit of email
	raw := m.Message("Tägliche Übersicht", "First line\n"+long+"\nlast £ line", time.Date(2026, 3, 4, 21, 0, 0, 0, time.UTC))

	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if got := msg.Header.Get("From"); got != "bot@example.com" {
		t.Errorf("From = %q", got)
	}
	if got := msg.Header.Get("To"); got != "a@example.com, b@example.com" {
		t.Errorf("To = %q", got)
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if len(line) > 78 {
			t.Fatalf("a line is %d characters long; email allows 78 in this encoding", len(line))
		}
	}
	decoded, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if got := strings.ReplaceAll(string(decoded), "\r\n", "\n"); got != "First line\n"+long+"\nlast £ line" {
		t.Errorf("the body did not survive encoding")
	}
}

func TestValidateNamesWhatIsMissing(t *testing.T) {
	err := NewClient(ClientConfig{Host: "smtp.example.com"}).Validate()
	if err == nil || !strings.Contains(err.Error(), "SMTP_USER, SMTP_PASSWORD, EMAIL_TO") {
		t.Errorf("got %v", err)
	}
}
