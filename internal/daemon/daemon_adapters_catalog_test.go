package daemon

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
)

func TestCompactCatalogDescription_TruncatesToOneLine(t *testing.T) {
	long := "Search the mailbox using structured IMAP filters.\nSecond paragraph with parameter guidance and examples."
	got := compactCatalogDescription(long, 80)
	if strings.Contains(got, "\n") {
		t.Fatalf("expected single line, got %q", got)
	}
	if len([]rune(got)) > 80 {
		t.Fatalf("expected <= 80 runes, got %d (%q)", len([]rune(got)), got)
	}
	if !strings.HasPrefix(got, "Search the mailbox using structured IMAP filters.") {
		t.Fatalf("expected first sentence preserved, got %q", got)
	}

	// Negative maxRunes disables truncation (while still collapsing whitespace to one line).
	full := compactCatalogDescription(long, -1)
	wantFull := "Search the mailbox using structured IMAP filters. Second paragraph with parameter guidance and examples."
	if full != wantFull {
		t.Fatalf("negative maxRunes must preserve full description, got %q", full)
	}

	// Zero falls back to core.DefaultToolCatalogDescMaxRunes.
	veryLong := strings.Repeat("word ", 40)
	def := compactCatalogDescription(veryLong, 0)
	if len([]rune(def)) > core.DefaultToolCatalogDescMaxRunes {
		t.Fatalf("zero maxRunes must cap at DefaultToolCatalogDescMaxRunes (%d), got %d",
			core.DefaultToolCatalogDescMaxRunes, len([]rune(def)))
	}
}

func TestRenderToolCatalogWithMaxRunes(t *testing.T) {
	entries := []agenttools.ToolCatalogEntry{
		{
			Name:        "search_mail",
			Description: "Search mailbox messages by sender, subject, date, or full text. Use list_mail_folders first when the folder name is unknown. Supports pagination.",
		},
	}
	compact := renderToolCatalogWithMaxRunes(entries, 60)
	full := renderToolCatalogWithMaxRunes(entries, -1)
	if len(compact) >= len(full) {
		t.Fatalf("compact catalog (%d bytes) should be smaller than full catalog (%d bytes)", len(compact), len(full))
	}
	if !strings.Contains(compact, "- search_mail:") {
		t.Fatalf("expected tool name in compact catalog, got %q", compact)
	}
}
