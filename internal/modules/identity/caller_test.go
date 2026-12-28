package identity

import (
	"testing"

	"github.com/google/uuid"
)

// TestCaller: a request knows who makes it once someone is known.
func TestCaller(t *testing.T) {
	ctx := t.Context()
	if p, a := PrincipalFrom(ctx), ActorFrom(ctx); p != nil || a != (Actor{}) {
		t.Errorf("before anyone is known: %+v, %+v", p, a)
	}
	p, a := &Principal{UserID: uuid.New()}, Actor{KeyID: uuid.New()}
	ctx = WithActor(WithPrincipal(ctx, p), a)
	if PrincipalFrom(ctx) != p || ActorFrom(ctx) != a {
		t.Errorf("then: %+v, %+v", PrincipalFrom(ctx), ActorFrom(ctx))
	}
}
