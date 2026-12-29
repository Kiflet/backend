package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A stopping server answers on the connections it has, each ending with
// its answer, and refuses new ones.
func TestDrain(t *testing.T) {
	d := &drain{next: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })}
	srv := httptest.NewServer(d)
	defer srv.Close()
	ask := func(c *http.Client) (closes bool, err error) {
		t.Helper()
		res, err := c.Get(srv.URL)
		if err != nil {
			return false, err
		}
		defer res.Body.Close()
		if b, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusOK || string(b) != "ok" {
			t.Errorf("answered %d %q", res.StatusCode, b)
		}
		return res.Close, nil
	}
	kept := &http.Client{Transport: &http.Transport{}}
	if closes, err := ask(kept); err != nil || closes {
		t.Fatalf("running: closes %v, %v", closes, err)
	}
	go d.start(srv.Listener)
	for !d.on.Load() {
		time.Sleep(time.Millisecond)
	}
	if closes, err := ask(kept); err != nil || !closes {
		t.Errorf("stopping, on the connection it had: closes %v, %v", closes, err)
	}
	// The listener closes just after it says that it is stopping.
	for giveUp := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := ask(&http.Client{Transport: &http.Transport{}}); err != nil {
			break
		}
		if time.Now().After(giveUp) {
			t.Fatal("stopping: still takes new connections")
		}
	}
}
