package tools

import (
	"strings"
	"testing"
)

// The channel-health tool's description must semantically cover integration-health
// queries (e.g. "check the health of all integrations") so the embedder-ranked tool
// surface RETRIEVES it. The recorded gap (dev 2026-06-27): an integration-health query
// got a surface WITHOUT get_channel_health because the description said only "channel
// adapters", not "integrations". This guards the vocabulary (aligned with
// semantic-not-literal matching -- no intent pin added); the actual ranking improvement
// is verified at runtime via the embedder.
func TestChannelHealthTool_DescriptionCoversIntegrationHealthVocabulary(t *testing.T) {
	desc := strings.ToLower((&ChannelHealthTool{}).Description())
	for _, term := range []string{"integration", "health", "connect", "configured", "channel"} {
		if !strings.Contains(desc, term) {
			t.Errorf("get_channel_health description must include %q so integration-health queries retrieve it; got %q", term, desc)
		}
	}
}
