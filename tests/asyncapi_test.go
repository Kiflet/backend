package tests

import (
	"maps"
	"os"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	integrationsdomain "github.com/kiflet/backend/internal/modules/integrations/domain"
)

// TestAsyncAPIMatchesTheCode: api/asyncapi/live.yaml has a message for each kind of
// live update that the code sends, and webhooks.yaml one for each webhook event, and
// neither has any other.
func TestAsyncAPIMatchesTheCode(t *testing.T) {
	sent := slices.Sorted(maps.Keys(constantsOf(t, "internal/platform/live", "Kind")))
	if got := asyncMessages(t, "../api/asyncapi/live.yaml"); !slices.Equal(got, sent) {
		t.Errorf("api/asyncapi/live.yaml has %v; the code sends %v", got, sent)
	}
	webhooks := slices.Sorted(slices.Values(append(slices.Clone(integrationsdomain.Events), integrationsdomain.Test)))
	if got := asyncMessages(t, "../api/asyncapi/webhooks.yaml"); !slices.Equal(got, webhooks) {
		t.Errorf("api/asyncapi/webhooks.yaml has %v; the code sends %v", got, webhooks)
	}
}

// asyncMessages are the messages that an AsyncAPI document names, in order.
func asyncMessages(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Messages map[string]any `yaml:"messages"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return slices.Sorted(maps.Keys(doc.Components.Messages))
}
