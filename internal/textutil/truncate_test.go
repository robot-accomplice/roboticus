package textutil

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// multibyteCorpus mixes widths deliberately. The defect is INPUT-DEPENDENT: a budget of 120 divides
// evenly by 4 and by 3, so pure-emoji and pure-CJK text truncate cleanly at it while mixed-width
// text does not. A corpus of one width would pass against the broken implementation.
var multibyteCorpus = []string{
	"naïve café naïve café naïve café naïve café naïve café naïve café",
	strings.Repeat("👍", 60),
	strings.Repeat("日本語テキスト", 30),
	"a👍b日c naïve d😀e 中文 fé",
	"plain ascii only, no multi-byte runes at all",
	"é",
	"👍",
	"",
}

// THE PROPERTY, over every input and EVERY budget. A defect that fires only at certain budgets is
// what let this survive four separate fixes, so the budget is swept rather than sampled.
func TestTruncateBytes_AlwaysValidUTF8AndAPrefix(t *testing.T) {
	for _, s := range multibyteCorpus {
		for budget := 0; budget <= len(s)+4; budget++ {
			got := TruncateBytes(s, budget)
			if !utf8.ValidString(got) {
				t.Fatalf("TruncateBytes(%q, %d) = %q: invalid UTF-8. json.Marshal will not error on "+
					"this, it substitutes U+FFFD, so the original byte is lost silently.", s, budget, got)
			}
			if !strings.HasPrefix(s, got) {
				t.Fatalf("TruncateBytes(%q, %d) = %q: not a prefix of the input", s, budget, got)
			}
			if len(got) > budget && budget >= 0 {
				t.Fatalf("TruncateBytes(%q, %d) = %q: %d bytes exceeds the budget", s, budget, got, len(got))
			}
		}
	}
}

// The corruption is only invisible because of what happens NEXT: json.Marshal accepts invalid UTF-8
// and silently substitutes U+FFFD, so a truncated record round-trips looking fine while the original
// byte is unrecoverable. This pins the whole path, not just the slice.
func TestTruncateBytes_SurvivesTheJSONRoundTripThatHidTheDefect(t *testing.T) {
	const s = "naïve café naïve café"
	for budget := 1; budget < len(s); budget++ {
		got := TruncateBytes(s, budget)
		raw, err := json.Marshal(map[string]string{"result_summary": got})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var back map[string]string
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if back["result_summary"] != got {
			t.Fatalf("budget %d: value changed across a JSON round trip (%q -> %q). That is the "+
				"silent U+FFFD substitution, and it is why nothing reported this.",
				budget, got, back["result_summary"])
		}
		if strings.ContainsRune(back["result_summary"], '�') && !strings.ContainsRune(s, '�') {
			t.Fatalf("budget %d: U+FFFD appeared in a string that had none", budget)
		}
	}
}

// The naive implementation, kept as the thing being ruled out: the test corpus must actually be able
// to catch it, or this whole file is decoration.
func TestTruncateBytes_CorpusWouldCatchTheNaiveImplementation(t *testing.T) {
	naive := func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		return s[:n]
	}
	var caught bool
	for _, s := range multibyteCorpus {
		for budget := 0; budget <= len(s); budget++ {
			if !utf8.ValidString(naive(s, budget)) {
				caught = true
			}
		}
	}
	if !caught {
		t.Fatal("the corpus never produces invalid UTF-8 under a raw byte slice, so it cannot " +
			"distinguish the fix from the defect. Add mixed-width text.")
	}
}

func TestTruncateBytesWithSuffix_BudgetIncludesTheSuffix(t *testing.T) {
	const s = "naïve café naïve café naïve café"
	for budget := 1; budget < len(s); budget++ {
		got := TruncateBytesWithSuffix(s, budget, "...")
		if !utf8.ValidString(got) {
			t.Fatalf("budget %d: %q is invalid UTF-8", budget, got)
		}
		if len(got) > budget {
			t.Fatalf("budget %d: %q is %d bytes -- the suffix must fit INSIDE the budget, or a "+
				"truncation overshoots the limit it was called to enforce", budget, got, len(got))
		}
	}
	if got := TruncateBytesWithSuffix("short", 100, "..."); got != "short" {
		t.Errorf("a string within budget must be returned unchanged, with no suffix; got %q", got)
	}
}

// TestTailBytes_AlwaysValidUTF8AndASuffix is TruncateBytes's mirror, and it matters for the same
// reason: a byte budget lands inside a multi-byte rune sooner or later, json.Marshal substitutes
// U+FFFD for the invalid UTF-8 rather than erroring, and the corruption reaches the record.
//
// The head-keeping version walks BACKWARD to a rune start; the tail-keeping version must walk
// FORWARD, which is the easy thing to get backwards when copying it.
func TestTailBytes_AlwaysValidUTF8AndASuffix(t *testing.T) {
	// Mixed widths so the budget lands mid-rune at some sizes and not others — the input-dependence
	// that makes this class read as flakiness.
	s := "ascii-" + strings.Repeat("é☃🙂x", 40)
	for budget := 0; budget <= len(s)+4; budget++ {
		got := TailBytes(s, budget)
		if !utf8.ValidString(got) {
			t.Fatalf("budget %d produced invalid UTF-8", budget)
		}
		if len(got) > budget && budget > 0 {
			t.Fatalf("budget %d returned %d bytes: the budget is a limit", budget, len(got))
		}
		if !strings.HasSuffix(s, got) {
			t.Fatalf("budget %d returned text that is not a SUFFIX of the input; a tail truncation "+
				"must keep the end verbatim, got %q", budget, got)
		}
	}
	if got := TailBytes(s, len(s)+10); got != s {
		t.Error("a budget larger than the string must return it unchanged")
	}
	if got := TailBytes(s, 0); got != "" {
		t.Errorf("a zero budget must return empty, got %q", got)
	}
}

// UpperFirst must upper-case a whole first character: the byte-slice form it replaces split "élan"
// into invalid UTF-8.
func TestUpperFirst(t *testing.T) {
	for in, want := range map[string]string{"élan": "Élan", "high": "High", "": "", "ß": "ß", "1st": "1st"} {
		if got := UpperFirst(in); got != want || !utf8.ValidString(got) {
			t.Errorf("UpperFirst(%q) = %q, want %q", in, got, want)
		}
	}
}
