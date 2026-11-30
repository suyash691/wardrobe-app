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

// fakeSMTP speaks just enough of the protocol for one message.
func fakeSMTP(t *testing.T, failAt string) (net.Addr, <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := func(s string) { conn.Write([]byte(s + "\r\n")) }
		w("220 fake ESMTP")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					got <- data.String()
					w("250 queued")
					continue
				}
				data.WriteString(line + "\n")
				continue
			}
			verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
			if verb == failAt {
				w("550 nope")
				continue
			}
			switch verb {
			case "EHLO", "HELO":
				w("250-fake")
				w("250 AUTH PLAIN")
			case "AUTH":
				w("235 ok")
			case "MAIL", "RCPT":
				w("250 ok")
			case "DATA":
				w("354 go")
				inData = true
			case "QUIT":
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return ln.Addr(), got
}

func newClient(addr net.Addr, user string) *SMTP {
	host, port, _ := net.SplitHostPort(addr.String())
	var p int
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	s := New(Config{Host: host, Port: p, From: "wardrobe@example.com", Username: user, Password: "x"})
	s.dial = func(ctx context.Context, a string) (net.Conn, error) { return net.DialTimeout("tcp", a, time.Second) }
	return s
}

func TestSend(t *testing.T) {
	addr, got := fakeSMTP(t, "")
	s := newClient(addr, "user")
	if err := s.Send(context.Background(), Message{To: "ana@example.com", Subject: "Reset your password", Body: "Click https://w/reset/x"}); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		for _, want := range []string{"To: ana@example.com", "Subject: Reset your password", "Click https://w/reset/x", "charset=utf-8"} {
			if !strings.Contains(msg, want) {
				t.Errorf("missing %q in\n%s", want, msg)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no message")
	}
}

func TestSend_errors(t *testing.T) {
	if err := New(Config{}).Send(context.Background(), Message{}); !errors.Is(err, ErrDisabled) {
		t.Error("disabled")
	}
	if !New(Config{Host: "h", From: "f"}).Enabled() || New(Config{Host: "h"}).Enabled() {
		t.Error("Enabled")
	}
	addr, _ := fakeSMTP(t, "")
	s := newClient(addr, "")
	if err := s.Send(context.Background(), Message{To: "a@x\r\nBcc: b@x", Subject: "s"}); err == nil {
		t.Error("header injection")
	}
	for _, verb := range []string{"MAIL", "RCPT", "DATA", "AUTH"} {
		addr, _ := fakeSMTP(t, verb)
		s := newClient(addr, "user")
		if err := s.Send(context.Background(), Message{To: "a@x.io", Subject: "s", Body: "b"}); err == nil {
			t.Errorf("%s failure not reported", verb)
		}
	}
	s = newClient(addr, "")
	s.dial = func(ctx context.Context, a string) (net.Conn, error) { return nil, errors.New("down") }
	if err := s.Send(context.Background(), Message{To: "a@x.io"}); err == nil {
		t.Error("dial error")
	}
	real := New(Config{Host: "127.0.0.1", Port: 1, From: "f"})
	real.Timeout = 200 * time.Millisecond
	if err := real.Send(context.Background(), Message{To: "a@x.io"}); err == nil {
		t.Error("default dialer to closed port")
	}
	addr, _ = fakeSMTP(t, "")
	s = newClient(addr, "")
	s.StartTLS = true
	if err := s.Send(context.Background(), Message{To: "a@x.io"}); err == nil {
		t.Error("starttls against plain server should fail")
	}
	addr, _ = fakeSMTP(t, "")
	s = newClient(addr, "")
	s.Port = 465
	s.Timeout = 300 * time.Millisecond
	host, _, _ := net.SplitHostPort(addr.String())
	s.dial = func(ctx context.Context, a string) (net.Conn, error) {
		return net.DialTimeout("tcp", addr.String(), time.Second)
	}
	_ = host
	if err := s.Send(context.Background(), Message{To: "a@x.io"}); err == nil {
		t.Error("implicit tls against plain server should fail")
	}
}
