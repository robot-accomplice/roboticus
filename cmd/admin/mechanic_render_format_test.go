package admin

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"kopos/internal/core"
	"kopos/internal/mechanic"
)

// TestPrintMechanicProposal_WrapsLongDetailWithinColumn pins the operator-raised fix:
// a long proposal (a dead-provider path plus an explanation and exact remediation
// steps) must WRAP within the terminal width with every line carrying the indent,
// instead of running edge-to-edge off the terminal as one unwrapped line.
func TestPrintMechanicProposal_WrapsLongDetailWithinColumn(t *testing.T) {
	viper.Set("color", "off")
	defer viper.Set("color", "")
	t.Setenv("COLUMNS", "80")

	var buf bytes.Buffer
	printMechanicProposalTo(&buf, mechanic.Action{
		Summary:     `models.primary references dead provider: "ghostprovider/some-model" (provider "ghostprovider" is not configured and is not a known bundled provider)`,
		Reversal:    "the mechanic does not edit model references automatically",
		Remediation: "repoint models.primary to a configured provider (e.g. `kopos config set models.primary <provider>/<model>`), or add the missing [providers.ghostprovider] entry so the reference resolves",
	})

	out := buf.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("a long proposal must wrap into multiple lines, got %d:\n%s", len(lines), out)
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, mechanicProposalIndent) {
			t.Fatalf("wrapped line %d is not indented under its row: %q", i, line)
		}
		if w := core.CLIVisibleWidth(line); w > 80 {
			t.Fatalf("wrapped line %d exceeds the terminal width 80 (=%d): %q", i, w, line)
		}
	}
	// The exact remediation steps must be rendered (no finding dead-ends without
	// telling the operator how to act).
	//
	// Whitespace is COLLAPSED before matching, because the phrase is wrapped and where it wraps
	// depends on the width of the words around it. The product rename moved that wrap point --
	// "kopos" is shorter than the old name, so the renderer began splitting the command mid-phrase
	// and a contiguous-substring check failed on output that was perfectly correct. The intent is
	// "the remediation is present", not "these bytes are adjacent", so the assertion now says that.
	flat := strings.Join(strings.Fields(out), " ")
	if !strings.Contains(flat, "To fix:") || !strings.Contains(flat, "config set models.primary") {
		t.Fatalf("remediation steps not rendered:\n%s", out)
	}
}

// TestPrintMechanicActionBody_StatusColumnAligned pins the column-alignment fix: the
// detail column starts at the same visible offset regardless of status length (a short
// "healthy" and the longest "needs_manual_action" both leave detail aligned).
func TestPrintMechanicActionBody_StatusColumnAligned(t *testing.T) {
	viper.Set("color", "off")
	defer viper.Set("color", "")

	detailCol := func(status, detail string) int {
		var buf bytes.Buffer
		printMechanicActionBodyTo(&buf, mechanicRepairAction{Name: "x", Status: status, Detail: detail})
		s := buf.String()
		return core.CLIVisibleWidth(s[:strings.Index(s, detail)])
	}
	healthy := detailCol("healthy", "AAAdetail")
	manual := detailCol("needs_manual_action", "BBBdetail")
	if healthy != manual {
		t.Fatalf("detail column not aligned across statuses: healthy=%d needs_manual_action=%d", healthy, manual)
	}
}
