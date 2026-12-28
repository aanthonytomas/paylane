package mail

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNewParsesConfig(t *testing.T) {
	if m, err := New("", "a@b.co"); err != nil || m != (Disabled{}) {
		t.Fatalf("empty URL should disable mail: %v %v", m, err)
	}
	if err := (Disabled{}).Send(context.Background(), Message{}); !errors.Is(err, ErrDisabled) {
		t.Fatal("disabled mailer must refuse")
	}
	for _, bad := range []string{"http://x:25", "smtp://host", "smtp://:25", "::"} {
		if _, err := New(bad, "a@b.co"); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
	if _, err := New("smtp://mailpit:1025", "not an address"); err == nil {
		t.Error("bad from address should be rejected")
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	m, _ := New("smtp://mailpit:1025", "Settlequill <no-reply@mail.example.com>")
	s := m.(*SMTP)
	if _, _, err := s.build(Message{To: "a@b.co", Subject: "hi\r\nBcc: x@y.z", Text: "x"}); err == nil {
		t.Fatal("subject with a newline must be rejected")
	}
	if _, _, err := s.build(Message{To: "a@b.co\r\nBcc: x@y.z", Subject: "hi", Text: "x"}); err == nil {
		t.Fatal("recipient with a newline must be rejected")
	}
	raw, to, err := s.build(Message{To: "Ana <ana@example.com>", Subject: "Café", Text: "line one\nline two"})
	if err != nil || to != "ana@example.com" {
		t.Fatal(err)
	}
	msg := string(raw)
	for _, want := range []string{"From: \"Settlequill\" <no-reply@mail.example.com>\r\n", "Subject: =?utf-8?q?Caf=C3=A9?=\r\n",
		"@mail.example.com>\r\n", "line one\r\nline two"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}

// TestSendTalksSMTP runs a minimal SMTP server, like Mailpit without TLS or auth.
func TestSendTalksSMTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			serveSMTP(c, got)
		}
	}()

	m, err := New("smtp://"+ln.Addr().String()+"?tls=off", "no-reply@mail.example.com")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Send(ctx, Message{To: "ana@example.com", Subject: "Hello", Text: "Sign in here"}); err != nil {
		t.Fatal(err)
	}
	if body := <-got; !strings.Contains(body, "Subject: Hello") || !strings.Contains(body, "Sign in here") {
		t.Fatalf("server received:\n%s", body)
	}

	// Without tls=off, a server that offers no STARTTLS gets nothing.
	m, _ = New("smtp://user:secret@"+ln.Addr().String(), "no-reply@mail.example.com")
	if err := m.Send(ctx, Message{To: "ana@example.com", Subject: "x", Text: "x"}); err == nil {
		t.Fatal("mail must never be sent in clear text unless tls=off was chosen")
	}
	if _, err := New("smtp://user:secret@"+ln.Addr().String()+"?tls=off", "no-reply@mail.example.com"); err == nil {
		t.Fatal("credentials with tls=off must be rejected")
	}
}

func serveSMTP(c net.Conn, got chan<- string) {
	defer c.Close()
	r := bufio.NewReader(c)
	reply := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	reply("220 test")
	var data strings.Builder
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case inData && line == ".\r\n":
			inData = false
			reply("250 queued")
			got <- data.String()
		case inData:
			data.WriteString(line)
		case strings.HasPrefix(line, "EHLO"):
			reply("250 test")
		case strings.HasPrefix(line, "DATA"):
			inData = true
			reply("354 go")
		case strings.HasPrefix(line, "QUIT"):
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}
