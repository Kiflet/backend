package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestPost(t *testing.T) {
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("n\x00o" + strings.Repeat("x", 5000)))
	}))
	defer srv.Close()
	at := time.Unix(1614265330, 0)
	res, err := newClient("Kiflet", true, time.Now).post(t.Context(), srv.URL+"/hooks", message{
		ID: "msg_1", At: at, Signature: "v1,abc", Body: []byte(`{"a":1}`),
	})
	if err != nil || res.Status != http.StatusFound || res.taken() || res.Took <= 0 {
		t.Errorf("answered %+v, %v", res, err)
	}
	if want := "no" + strings.Repeat("x", 498) + "…"; res.Says != want {
		t.Errorf("says %q", res.Says)
	}
	if got.URL.Path != "/hooks" || got.Method != http.MethodPost || string(body) != `{"a":1}` {
		t.Errorf("%s %s: %s", got.Method, got.URL.Path, body)
	}
	for name, want := range map[string]string{
		"Content-Type": "application/json", "User-Agent": "Kiflet-Webhooks/1", "webhook-id": "msg_1",
		"webhook-timestamp": "1614265330", "webhook-signature": "v1,abc",
	} {
		if got.Header.Get(name) != want {
			t.Errorf("%s: %q, want %q", name, got.Header.Get(name), want)
		}
	}
	if _, err := newClient("Kiflet", true, time.Now).post(t.Context(), "https://a b", message{}); err == nil {
		t.Error("sent to what is no address")
	}
}

// TestPostStaysOnTheInternet: the address is checked again as the message goes out, so a
// name that leads to this machine is stopped there too.
func TestPostStaysOnTheInternet(t *testing.T) {
	var reached atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer srv.Close()
	byName := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	res, err := newClient("Kiflet", false, time.Now).post(t.Context(), byName, message{})
	if !errors.Is(err, errPrivate) || res.Status != 0 || reached.Load() > 0 {
		t.Errorf("sent to this machine: %+v, %v", res, err)
	}
	if res, err := newClient("Kiflet", true, time.Now).post(t.Context(), byName, message{}); err != nil || !res.taken() {
		t.Errorf("in development: %+v, %v", res, err)
	}
	if err := onlyPublic("tcp", "nowhere", nil); !errors.Is(err, errPrivate) {
		t.Errorf("to what is no address: %v", err)
	}
	if err := onlyPublic("tcp", "196.188.0.1:443", nil); err != nil {
		t.Errorf("to a public address: %v", err)
	}
}

func TestTaken(t *testing.T) {
	for status, want := range map[int32]bool{0: false, 199: false, 200: true, 204: true, 299: true, 300: false, 404: false, 500: false} {
		if (answer{Status: status}).taken() != want {
			t.Errorf("%d is taken: %v", status, !want)
		}
	}
}

func TestWhyNot(t *testing.T) {
	for want, failure := range map[string]error{
		"The receiver answered 410 Gone.":                                     nil,
		"The address leads to a private network, which webhooks don't reach.": &net.OpError{Err: errPrivate},
		"The address's name couldn't be found (erp.example.com).": &net.OpError{
			Err: &net.DNSError{Name: "erp.example.com", IsNotFound: true},
		},
		"The receiver didn't answer within 10 seconds.": context.DeadlineExceeded,
		"The receiver refused the connection.":          &net.OpError{Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		"EOF":                                           io.EOF,
		strings.Repeat("x", 300):                        errors.New(strings.Repeat("x", 301)),
	} {
		if got := whyNot(answer{Status: http.StatusGone}, failure); got != want {
			t.Errorf("%v: %q, want %q", failure, got, want)
		}
	}
}
