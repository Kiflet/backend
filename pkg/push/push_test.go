package push_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/push"
)

func TestValid(t *testing.T) {
	for token, want := range map[string]bool{
		"ExponentPushToken[xxxxxxxxxxxxxxxxxxxxxx]": true,
		"ExpoPushToken[abc-_123]":                   true,
		"ExponentPushToken[]":                       false,
		"ExponentPushToken[abc":                     false,
		"ExponentPushToken[a b]":                    false,
		"ExponentPushToken[a][b]":                   false,
		"fcm-token":                                 false,
		"":                                          false,
		"ExponentPushToken[" + strings.Repeat("x", 201) + "]": false,
	} {
		if got := push.Valid(token); got != want {
			t.Errorf("Valid(%q) = %v", token, got)
		}
	}
}

// expo is a server that answers with status and body, and keeps the last
// request.
func expo(t *testing.T, status int, body string) (*push.Expo, *http.Request, *[]byte) {
	t.Helper()
	got, raw := &http.Request{}, &[]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r.Clone(context.Background())
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		*raw = b
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return push.NewExpo(srv.URL+"/", "secret"), got, raw
}

func TestExpoSend(t *testing.T) {
	e, req, raw := expo(t, 200, `{"data":[{"status":"ok","id":"T1"},
		{"status":"error","message":"\"ExponentPushToken[b]\" is not registered","details":{"error":"DeviceNotRegistered"}},
		{"status":"error","message":"about ExponentPushToken[c]","details":{"error":"MessageTooBig"}}]}`)
	tickets, err := e.Send(context.Background(), []push.Message{
		{To: "ExponentPushToken[a]", Title: "New load 7K3M", Body: "To Adama", Data: map[string]string{"type": "load_assigned"}, Channel: "work", Tag: "load:1", TTL: time.Hour},
		{To: "ExponentPushToken[b]"}, {To: "ExponentPushToken[c]"},
	})
	if err != nil || len(tickets) != 3 {
		t.Fatalf("%v, %v", tickets, err)
	}
	if tickets[0].ID != "T1" || tickets[0].Err != nil {
		t.Errorf("the first: %+v", tickets[0])
	}
	if !errors.Is(tickets[1].Err, push.ErrGone) {
		t.Errorf("a phone without the app: %v", tickets[1].Err)
	}
	if err := tickets[2].Err; err == nil || errors.Is(err, push.ErrGone) || strings.Contains(err.Error(), "PushToken") {
		t.Errorf("a message too big: %v (no token may be in it)", err)
	}
	if req.URL.Path != "/send" || req.Header.Get("Authorization") != "Bearer secret" {
		t.Errorf("sent to %s with %q", req.URL.Path, req.Header.Get("Authorization"))
	}
	var sent []map[string]any
	if err := json.Unmarshal(*raw, &sent); err != nil || len(sent) != 3 {
		t.Fatalf("%s: %v", *raw, err)
	}
	for field, want := range map[string]any{"to": "ExponentPushToken[a]", "title": "New load 7K3M", "channelId": "work", "priority": "high", "ttl": 3600.0, "tag": "load:1"} {
		if sent[0][field] != want {
			t.Errorf("%s is %v, want %v", field, sent[0][field], want)
		}
	}
}

func TestExpoSendFails(t *testing.T) {
	msg := []push.Message{{To: "ExponentPushToken[a]"}}
	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"too many":             {429, `{"errors":[{"code":"TOO_MANY_REQUESTS","message":"slow down"}]}`},
		"down":                 {503, `<html>`},
		"refused with a 200":   {200, `{"errors":[{"code":"UNAUTHORIZED"}]}`},
		"not JSON":             {200, `<html>`},
		"answers for too few":  {200, `{"data":[]}`},
		"no data and no error": {200, `{}`},
	} {
		e, _, _ := expo(t, answer.status, answer.body)
		if tickets, err := e.Send(context.Background(), msg); err == nil {
			t.Errorf("%s: taken as sent, %+v", name, tickets)
		}
	}
}

func TestExpoReceipts(t *testing.T) {
	e, req, raw := expo(t, 200, `{"data":{"A":{"status":"ok"},"B":{"status":"error","details":{"error":"DeviceNotRegistered"}},
		"C":{"status":"error","details":{"error":"InvalidCredentials"}}}}`)
	got, err := e.Receipts(context.Background(), []string{"A", "B", "C", "D"})
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.Path != "/getReceipts" || string(*raw) != `{"ids":["A","B","C","D"]}` {
		t.Errorf("asked %s for %s", req.URL.Path, *raw)
	}
	if a, ok := got["A"]; !ok || a != nil {
		t.Errorf("A: %v, %v", a, ok)
	}
	if !errors.Is(got["B"], push.ErrGone) {
		t.Errorf("B: %v", got["B"])
	}
	if got["C"] == nil || !strings.Contains(got["C"].Error(), "InvalidCredentials") {
		t.Errorf("C: %v", got["C"])
	}
	if _, ok := got["D"]; ok {
		t.Error("D has no receipt yet")
	}
}
