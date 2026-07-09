package admin

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/mechanic"
)

// TestPrintMechanicProposal_WrapsLongDetailWithinColumn pins the operator-raised fix:
// a long proposal (a dead-provider path plus an explanation) must WRAP within the
// terminal width with every line carrying the indent, instead of running edge-to-edge
// off the terminal as one unwrapped line.
func TestPrintMechanicProposal_WrapsLongDetailWithinColumn(t *testing.T) {
	viper.Set("color", "off")
	defer viper.Set("color", "")
	t.Setenv("COLUMNS", "80")

	var buf bytes.Buffer
	printMechanicProposalTo(&buf, mechanic.Action{
		Summary:  `models.primary references dead provider: "bundled-llama.cpp/Qwen2.5-7B-Instruct-Q4_K_M.gguf" (provider "bundled-llama.cpp" is not configured and is not a known bundled provider)`,
		Reversal: "manual: needs your action; the mechanic never auto-removes a model reference (it may become live once you add the provider)",
	})

	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("a long proposal must wrap into multiple lines, got %d:\n%s", len(lines), buf.String())
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, mechanicProposalIndent) {
			t.Fatalf("wrapped line %d is not indented under its row: %q", i, line)
		}
		if w := core.CLIVisibleWidth(line); w > 80 {
			t.Fatalf("wrapped line %d exceeds the terminal width 80 (=%d): %q", i, w, line)
		}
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
