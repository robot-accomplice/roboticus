package admin

import (
	"strings"
	"testing"

	"github.com/spf13/viper"

	"roboticus/internal/mechanic"
)

// TestRenderMechanicApplyResult_SurfacesPerItemFailures pins the operator-facing
// half of per-item apply resilience: a failed item is rendered with its reason
// (never swallowed), the successes are still shown, and a partial-failure summary
// appears — instead of one failure aborting the whole report. This is the CLI
// projection of the v1.5.1 fix (one SQLITE_BUSY must not hide the other 43).
func TestRenderMechanicApplyResult_SurfacesPerItemFailures(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	result := mechanic.ApplyResult{
		Domains: []mechanic.ApplyDomainResult{{
			Domain:  mechanic.DomainPluginsSkills,
			Applied: []mechanic.Action{{Summary: "skill a: retired"}},
			Failed: []mechanic.Action{{
				Summary: "skill audit-service: retire failed",
				Error:   "database is locked (5) (SQLITE_BUSY)",
			}},
		}},
		AppliedCount: 1,
		FailedCount:  1,
	}

	getOut := captureStdout(t)
	renderMechanicApplyResult(result)
	out := getOut()

	if !strings.Contains(out, "audit-service") || !strings.Contains(out, "SQLITE_BUSY") {
		t.Fatalf("failed item + reason must be surfaced, got:\n%s", out)
	}
	if !strings.Contains(out, "applied 1") {
		t.Fatalf("the applied item must still be shown, got:\n%s", out)
	}
	if !strings.Contains(out, "1 failed") {
		t.Fatalf("a partial-failure summary must appear, got:\n%s", out)
	}
}
