package memory

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestExtractGoalProducesValidUTF8 pins the memory-summary truncation invariant:
// truncating at a byte offset must never split a multi-byte UTF-8 character. A
// goal whose 200th byte lands inside a multi-byte rune was stored as invalid
// UTF-8 in memory_index.summary, which the Python MCP sqlite reader and the
// memory-grounding soak's persistence query both failed to decode
// ("Could not decode to UTF-8 column 'summary'").
func TestExtractGoalProducesValidUTF8(t *testing.T) {
	// 198 ASCII bytes, then a 3-byte rune straddling byte offset 200, no
	// sentence terminator -> the byte-slice path truncates mid-rune.
	content := strings.Repeat("a", 198) + "世界 and more text well beyond the cap"
	got := extractGoal(content)
	if !utf8.ValidString(got) {
		t.Fatalf("extractGoal returned invalid UTF-8 (truncated mid-rune): %q", got)
	}

	// Same hazard when the first sentence itself is over the cap.
	sentence := strings.Repeat("b", 198) + "世界 trailing words to force the cap. second sentence."
	if got := extractGoal(sentence); !utf8.ValidString(got) {
		t.Fatalf("extractGoal (first-sentence path) returned invalid UTF-8: %q", got)
	}
}

// TestExtractGoalDoesNotSplitTitleAbbreviation pins the memory-grounding
// confabulation RCA: "my mentor's name is Dr. Priya Venkataraman" was stored as
// "...Dr." because the first-sentence extractor treats the period in the title
// "Dr." as a sentence terminator, dropping the actual name. The full name must
// survive into the episode summary so recall does not return a truncated
// fragment the agent then can't complete.
func TestExtractGoalDoesNotSplitTitleAbbreviation(t *testing.T) {
	for _, content := range []string{
		"my mentor's name is Dr. Priya Venkataraman",
		"remember that Prof. Alan Turing was my advisor",
		"contact is Mr. John Smith for this",
	} {
		got := extractGoal(content)
		if strings.HasSuffix(strings.TrimSpace(got), ".") && len(got) < len(content) {
			t.Errorf("extractGoal split a title abbreviation: %q -> %q", content, got)
		}
	}
	if got := extractGoal("my mentor's name is Dr. Priya Venkataraman"); !strings.Contains(got, "Priya Venkataraman") {
		t.Errorf("extractGoal dropped the name after the title: %q", got)
	}
}
