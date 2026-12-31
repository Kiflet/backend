package sms

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/kiflet/backend/pkg/console"
)

// Mock stands in for a gateway: it prints messages to a console instead of sending them.
type Mock struct{ out *console.Console }

// NewMock makes a stand-in that prints to out.
func NewMock(out *console.Console) *Mock { return &Mock{out: out} }

// Name is Provider's.
func (*Mock) Name() string { return "mock" }

// Send prints a message. It refuses the numbers that a gateway would.
func (m *Mock) Send(_ context.Context, to, message string) (string, error) {
	if _, err := international(to); err != nil {
		return "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	m.out.Print(console.Item{Kind: "sms", To: to, Body: message})
	return "mock-" + rand.Text(), nil
}
