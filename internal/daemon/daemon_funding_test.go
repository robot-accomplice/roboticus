package daemon

import (
	"strings"
	"testing"
)

// TestFundingOperatorText pins the user-facing recovery journey copy: the paused
// message must name the provider and BOTH recovery paths (auto-retry and the
// immediate reset command) so the user knows how to get funding back; the
// restored message must confirm the provider is in rotation again. This is the
// visible half of funding-aware routing — deprioritizing a provider silently is
// not a recovery path.
func TestFundingOperatorText(t *testing.T) {
	paused := fundingOperatorText("moonshot", true)
	for _, want := range []string{"moonshot", "out of credits", "paused", "circuit reset moonshot", "automatically"} {
		if !strings.Contains(paused, want) {
			t.Errorf("paused copy missing %q: %s", want, paused)
		}
	}

	restored := fundingOperatorText("moonshot", false)
	for _, want := range []string{"moonshot", "restored", "rotation"} {
		if !strings.Contains(restored, want) {
			t.Errorf("restored copy missing %q: %s", want, restored)
		}
	}
}
