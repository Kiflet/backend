package broker

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/logger"
)

func TestAddresses(t *testing.T) {
	for list, want := range map[string][]string{
		"":                         nil,
		"amqp://a/":                {"amqp://a/"},
		"amqp://a/,amqp://b/":      {"amqp://a/", "amqp://b/"},
		" amqp://a/ , amqp://b/, ": {"amqp://a/", "amqp://b/"},
	} {
		if got := addresses(list); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", list, got, want)
		}
	}
	if _, err := Dial(context.Background(), " , ", logger.Discard()); err == nil {
		t.Error("no address was accepted")
	}
}

// TestOpenTriesEveryNode: one that takes the connection and says nothing, as
// a machine that has just gone does, holds up the next only for nodeTimeout.
func TestOpenTriesEveryNode(t *testing.T) {
	asked := make(chan string, 4)
	node := func(name string) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				t.Cleanup(func() { _ = c.Close() })
				asked <- name
			}
		}()
		return "amqp://" + l.Addr().String() + "/"
	}
	b := &Broker{urls: []string{node("a"), node("b")}, log: logger.Discard()}
	start := time.Now()
	_, _, err := b.open("test")
	if err == nil {
		t.Fatal("connected to nodes that say nothing")
	}
	if n := len(strings.Split(err.Error(), "\n")); n != 2 {
		t.Errorf("%d errors, want one for each node: %v", n, err)
	}
	if took := time.Since(start); took > 2*nodeTimeout+2*time.Second {
		t.Errorf("took %s", took)
	}
	got := []string{<-asked, <-asked}
	slices.Sort(got)
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("asked %v, want both", got)
	}
}
