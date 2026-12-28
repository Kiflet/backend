package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// lines logs what log does, and returns each line read back.
func lines(t *testing.T, o Options, log func(*slog.Logger)) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	o.Output = &out
	log(New(o))
	var all []map[string]any
	for dec := json.NewDecoder(&out); ; {
		var line map[string]any
		if err := dec.Decode(&line); errors.Is(err, io.EOF) {
			return all
		} else if err != nil {
			t.Fatalf("not JSON: %v", err)
		}
		all = append(all, line)
	}
}

// Whatever reads the logs knows these names: they are the ones the logs had
// before log/slog.
func TestALineKeepsItsNames(t *testing.T) {
	got := lines(t, Options{}, func(log *slog.Logger) {
		log.With(slog.String("component", "relay")).WarnContext(t.Context(), "event not published",
			Err(io.ErrUnexpectedEOF), slog.Duration("retry_in", 1500*time.Microsecond), slog.Int("count", 2))
	})
	if len(got) != 1 {
		t.Fatalf("%d lines, want 1", len(got))
	}
	when, err := time.Parse(time.RFC3339, got[0]["time"].(string))
	if err != nil || time.Since(when) > time.Minute {
		t.Errorf("time %v: %v", got[0]["time"], err)
	}
	delete(got[0], "time")
	want := map[string]any{
		"level": "warn", "message": "event not published", "component": "relay",
		"error": "unexpected EOF", "retry_in": 1.5, "count": 2.0,
	}
	if len(got[0]) != len(want) {
		t.Errorf("got %v, want %v", got[0], want)
	}
	for k, v := range want {
		if got[0][k] != v {
			t.Errorf("%s is %v, want %v", k, got[0][k], v)
		}
	}
}

// A request's ID and its trace are on every line logged with its context,
// also by a logger that has attributes of its own, and on no other line.
func TestTheContextIsOnEveryLine(t *testing.T) {
	type traceKey struct{}
	trace := func(ctx context.Context) string { id, _ := ctx.Value(traceKey{}).(string); return id }
	ctx := With(t.Context(), slog.String("request_id", "a1"))
	first := With(ctx, slog.String("job", "first"))
	second := With(ctx, slog.String("job", "second"))
	traced := context.WithValue(ctx, traceKey{}, "4bf92f")
	got := lines(t, Options{TraceID: trace}, func(log *slog.Logger) {
		log.InfoContext(first, "one")
		log.InfoContext(second, "two")
		log.With(slog.String("component", "push")).InfoContext(traced, "three")
		log.WithGroup("load").InfoContext(ctx, "four", slog.Int("stops", 2))
		log.InfoContext(t.Context(), "five")
	})
	for i, want := range []map[string]any{
		{"request_id": "a1", "job": "first", "trace_id": nil},
		{"request_id": "a1", "job": "second", "trace_id": nil},
		{"request_id": "a1", "job": nil, "trace_id": "4bf92f", "component": "push"},
		{"message": "four"},
		{"request_id": nil, "job": nil, "trace_id": nil},
	} {
		for k, v := range want {
			if got[i][k] != v {
				t.Errorf("line %d: %s is %v, want %v", i+1, k, got[i][k], v)
			}
		}
	}
}

func TestSecretsAreHidden(t *testing.T) {
	var out bytes.Buffer
	for _, text := range []bool{false, true} {
		New(Options{Output: &out, Text: text}).InfoContext(t.Context(), "signed in",
			slog.String("password", "s3cret"), slog.Int("pin", 4821), slog.String("authorization", "Bearer s3cret"),
			slog.Group("sms", slog.String("code", "4821")), slog.String("user", "abebe"))
	}
	if got := out.String(); strings.Contains(got, "s3cret") || strings.Contains(got, "4821") {
		t.Errorf("a secret is in the log: %s", got)
	} else if strings.Count(got, "abebe") != 2 || strings.Count(got, "[hidden]") != 8 {
		t.Errorf("got %s", got)
	}
}

func TestLevel(t *testing.T) {
	for name, want := range map[string]string{
		"trace": "debug info warn error", "debug": "debug info warn error", "info": "info warn error",
		"": "info warn error", "loud": "info warn error", "WARN": "warn error", "error": "error",
		"fatal": "", "disabled": "",
	} {
		var got []string
		for _, line := range lines(t, Options{Level: Level(name)}, func(log *slog.Logger) {
			log.DebugContext(t.Context(), "debug")
			log.InfoContext(t.Context(), "info")
			log.WarnContext(t.Context(), "warn")
			log.ErrorContext(t.Context(), "error")
		}) {
			got = append(got, line["message"].(string))
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("LOG_LEVEL=%s logs %q, want %q", name, s, want)
		}
	}
}

func TestNoErrorIsLeftOut(t *testing.T) {
	got := lines(t, Options{}, func(log *slog.Logger) { log.InfoContext(t.Context(), "done", Err(nil)) })
	if _, there := got[0]["error"]; there || len(got[0]) != 3 {
		t.Errorf("got %v", got[0])
	}
}

func TestDiscard(t *testing.T) {
	if Discard().Enabled(t.Context(), slog.LevelError) {
		t.Error("it writes errors")
	}
}
