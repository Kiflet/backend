package mail

import (
	"context"
	"errors"
	"io"
	"mime/quotedprintable"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/console"
)

// fakeSMTP is just enough of a mail server to receive one message.
type fakeSMTP struct {
	addr string
	got  chan received
}

type received struct {
	from, to string
	data     string
}

// says is what the server answers instead of taking a command, by the command. An empty
// answer hangs up.
type says map[string]string

func startFakeSMTP(t *testing.T, on string, instead says) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", on+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSMTP{addr: ln.Addr().String(), got: make(chan received, 1)}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		f.serve(textproto.NewConn(conn), instead)
	}()
	return f
}

// serve answers one client until it leaves.
func (f *fakeSMTP) serve(tp *textproto.Conn, instead says) {
	var r received
	answer := func(command, usual string) bool {
		line, other := instead[command]
		if !other {
			line = usual
		}
		return line != "" && tp.PrintfLine("%s", line) == nil
	}
	if !answer("hello", "220 fake ESMTP") {
		return
	}
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		usual := "250 ok"
		switch command {
		case "EHLO", "HELO":
			usual = "250-fake\r\n250 AUTH PLAIN"
		case "AUTH":
			usual = "235 ok"
		case "MAIL":
			r.from = strings.Trim(strings.TrimPrefix(line, "MAIL FROM:"), "<>")
		case "RCPT":
			r.to = strings.Trim(strings.TrimPrefix(line, "RCPT TO:"), "<>")
		case "DATA":
			usual = "354 go ahead"
		case "QUIT":
			answer(command, "221 bye")
			f.got <- r
			return
		default:
			usual = "502 unknown"
		}
		if !answer(command, usual) {
			return
		}
		if command == "DATA" && instead[command] == "" {
			text, err := tp.ReadDotBytes()
			if r.data = string(text); err != nil || !answer("text", "250 queued") {
				return
			}
		}
	}
}

func TestSMTPDeliversUTF8Text(t *testing.T) {
	srv := startFakeSMTP(t, "127.0.0.1", nil)
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	s, err := New(Config{Provider: "smtp", SMTP: SMTP{
		Addr: srv.addr, Username: "u", Password: "p", From: "Kiflet <no-reply@kiflet.et>", Now: func() time.Time { return at },
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	link := "https://kiflet.example.et/reset/" + strings.Repeat("A", 80)
	err = s.Send(ctx, Message{To: "Almaz <almaz@example.et>", Subject: "ሰላም: reset your password", Text: "Hello,\nOpen " + link + "\n"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	r := <-srv.got
	if r.from != "no-reply@kiflet.et" || r.to != "almaz@example.et" {
		t.Errorf("envelope from %q to %q", r.from, r.to)
	}
	head, body, _ := strings.Cut(r.data, "\n\n")
	if !strings.Contains(head, "Date: Wed, 30 Dec 2026 09:00:00 +0000") || !strings.Contains(head, "@kiflet.et>") {
		t.Errorf("headers:\n%s", head)
	}
	if !strings.Contains(head, "Subject: =?utf-8?q?") || !strings.Contains(head, "charset=utf-8") {
		t.Errorf("headers:\n%s", head)
	}
	decoded, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(body)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decoded), link) {
		t.Errorf("the link did not survive encoding:\n%s", decoded)
	}
}

// TestSMTPSaysWhatWentWrong: a message that wasn't taken is an error, wherever the
// server stopped, so it is sent again.
func TestSMTPSaysWhatWentWrong(t *testing.T) {
	const here = "127.0.0.1"
	for name, c := range map[string]struct {
		on      string
		instead says
		want    string
	}{
		"busy":                    {here, says{"hello": "421 too many connections"}, "too many connections"},
		"hangs up":                {here, says{"EHLO": "", "HELO": ""}, "EOF"},
		"can't encrypt":           {here, says{"EHLO": "250-fake\r\n250 STARTTLS", "STARTTLS": "454 not now"}, "starttls: 454"},
		"the password is wrong":   {here, says{"AUTH": "535 no such account"}, "auth: 535"},
		"not in the clear":        {"127.0.0.2", nil, "auth: unencrypted connection"},
		"the sender is refused":   {here, says{"MAIL": "550 not from you"}, "not from you"},
		"the receiver is refused": {here, says{"RCPT": "550 no such mailbox"}, "no such mailbox"},
		"no message is taken":     {here, says{"DATA": "451 try later"}, "try later"},
		"this one isn't":          {here, says{"text": "552 too large"}, "too large"},
	} {
		t.Run(name, func(t *testing.T) {
			s := &SMTP{
				Addr: startFakeSMTP(t, c.on, c.instead).addr, Username: "u", Password: "p",
				From: "Kiflet <no-reply@kiflet.et>", Now: time.Now,
			}
			err := s.Send(t.Context(), Message{To: "almaz@example.et", Subject: "Hi", Text: "Body"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Send: %v, want %q", err, c.want)
			}
		})
	}
}

// TestSMTPNeedsAddresses: what can't be sent is refused before a server is asked.
func TestSMTPNeedsAddresses(t *testing.T) {
	const from, to = "no-reply@kiflet.et", "almaz@example.et"
	closed := startFakeSMTP(t, "127.0.0.1", says{"hello": ""}).addr
	for name, c := range map[string]struct{ addr, from, to, want string }{
		"from no one":       {closed, "", to, "MAIL_FROM"},
		"to no one":         {closed, from, "almaz", "recipient"},
		"no port":           {"mail", from, to, "SMTP_ADDR"},
		"no server":         {"127.0.0.1:1", from, to, "refused"},
		"no server for TLS": {"127.0.0.1:465", from, to, "refused"},
	} {
		s := &SMTP{Addr: c.addr, From: c.from, Now: time.Now}
		if err := s.Send(t.Context(), Message{To: c.to}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if name := (&SMTP{}).Name(); name != "smtp" {
		t.Errorf("Name: %q", name)
	}
}

func TestSMTPRequiresAServer(t *testing.T) {
	if _, err := New(Config{Provider: "smtp", SMTP: SMTP{From: "a@b.et"}}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	if _, err := New(Config{Provider: "smtp", SMTP: SMTP{Addr: "mail:587", From: "not an address"}}); err == nil {
		t.Fatal("accepted an invalid MAIL_FROM")
	}
	if _, err := New(Config{Provider: "carrier-pigeon"}); err == nil {
		t.Fatal("accepted an unknown provider")
	}
}

func TestMockPrintsToTheConsole(t *testing.T) {
	c := console.New(nil, time.Now)
	s, _ := New(Config{Provider: "mock", Console: c})
	if err := s.Send(context.Background(), Message{To: "almaz@example.et", Subject: "Hi", Text: "Body"}); err != nil {
		t.Fatal(err)
	}
	it, ok := c.Last("email", "almaz@example.et")
	if !ok || it.Title != "Hi" || it.Body != "Body" {
		t.Fatalf("console has %+v", it)
	}
}
