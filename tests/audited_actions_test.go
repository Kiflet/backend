package tests

import (
	"testing"

	audit "github.com/kiflet/backend/internal/modules/audit/domain"
)

// TestEveryAuditedActionHasWords: whatever the code writes in the audit log has words
// there, and so is among the actions that the operator filters by. One without would
// be read as its code.
func TestEveryAuditedActionHasWords(t *testing.T) {
	has := map[string]bool{}
	for _, a := range audit.Actions() {
		has[string(a)] = true
	}
	written := constantsOf(t, "internal/modules/audit/domain", "Action")
	if len(written) < 40 {
		t.Fatalf("found only %d actions in the code: %v", len(written), written)
	}
	for action, where := range written {
		if !has[action] {
			t.Errorf("%s: %q has no words in internal/modules/audit/domain/actions.go", where, action)
		}
	}
}
