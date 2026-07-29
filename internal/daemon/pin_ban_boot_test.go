package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// A pinned-and-banned model must be ANNOUNCED at boot, carrying the operator's
// own recorded reason.
//
// Encodes WHY announcing matters even though nothing breaks: routing survives the
// conflict by falling through to the next eligible model, so the daemon starts,
// answers turns, and looks healthy while the operator goes on believing the model
// they pinned is serving them. The silent success is the whole problem. The reason
// travels with it because a bare contradiction sends the operator hunting for the
// justification they already recorded.
func TestReportPinBanConflicts_AnnouncesWithRecordedReason(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "ollama/retired-model"
	cfg.Models.Policy = map[string]core.ModelPolicyConfig{
		"ollama/retired-model": {
			State:       "disabled",
			HumanReason: "latency nonviable on this 32 GB host",
		},
	}

	var advisories []string
	original := emitBootAdvisory
	emitBootAdvisory = func(msg string, _ func()) { advisories = append(advisories, msg) }
	t.Cleanup(func() { emitBootAdvisory = original })

	reportPinBanConflicts(&cfg)

	if len(advisories) != 1 {
		t.Fatalf("advisories = %v, want exactly one for the pinned+banned model", advisories)
	}
	got := advisories[0]
	for _, want := range []string{"ollama/retired-model", "primary", "disabled", "latency nonviable on this 32 GB host"} {
		if !strings.Contains(got, want) {
			t.Errorf("advisory is missing %q, so the operator cannot act on it: %q", want, got)
		}
	}
}

// A coherent config must stay silent. Encodes WHY: a boot advisory that fires on a
// healthy config trains the operator to skip past it, which costs the real one.
func TestReportPinBanConflicts_SilentWhenCoherent(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "ollama/healthy"
	cfg.Models.Policy = map[string]core.ModelPolicyConfig{
		"ollama/healthy": {State: "enabled"},
		"ollama/unused":  {State: "disabled"},
	}

	var advisories []string
	original := emitBootAdvisory
	emitBootAdvisory = func(msg string, _ func()) { advisories = append(advisories, msg) }
	t.Cleanup(func() { emitBootAdvisory = original })

	reportPinBanConflicts(&cfg)

	if len(advisories) != 0 {
		t.Fatalf("advisories = %v, want none: a banned model that is not routed to is not a conflict", advisories)
	}
}
