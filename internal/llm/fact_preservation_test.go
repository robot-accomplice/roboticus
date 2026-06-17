package llm

import "testing"

// scalarFacts is the shared fact-preservation table for the llm-layer
// compression site (SmartCompress). Each entry names a load-bearing scalar that
// the COMPRESSION defect class drops: counts, IDs, versions, and paths. The
// regression guarantee is that SmartCompress retains every listed scalar at any
// targetRatio — before the hard-keep rule a bare "160" could be evicted while
// the noun it quantified survived.
var scalarFacts = []struct {
	name    string
	input   string
	scalars []string
}{
	{
		name:    "file count",
		input:   "I scanned the repository and there are 160 markdown files plus assorted helper scripts that are not relevant to this particular task at hand right now.",
		scalars: []string{"160"},
	},
	{
		name:    "multiple counts",
		input:   "The audit surfaced 5 critical findings, 12 high severity issues, and 37 low severity nits across the whole codebase under review this cycle.",
		scalars: []string{"5", "12", "37"},
	},
	{
		name:    "file path",
		input:   "The bug is located in the helper that lives over in internal/agent/topic.go where the snippet truncation logic happens to currently reside today.",
		scalars: []string{"internal/agent/topic.go"},
	},
	{
		name:    "version and id",
		input:   "We shipped v1.2.0 and the offending commit is dcc362e1 which everyone should avoid cherry-picking into any of the downstream release branches going forward.",
		scalars: []string{"v1.2.0", "dcc362e1"},
	},
}

func TestSmartCompress_PreservesScalarsAtEveryRatio(t *testing.T) {
	ratios := []float64{0.1, 0.25, 0.5, 0.6, 0.75}
	for _, tc := range scalarFacts {
		for _, ratio := range ratios {
			out := SmartCompress(tc.input, ratio)
			for _, scalar := range tc.scalars {
				if !containsToken(out, scalar) {
					t.Errorf("%s @ ratio %.2f: scalar %q dropped from %q", tc.name, ratio, scalar, out)
				}
			}
		}
	}
}

func TestIsLoadBearingToken(t *testing.T) {
	keep := []string{"160", "v1.2.0", "dcc362e1", "internal/agent/topic.go", "C:\\Users", "3.14"}
	for _, tok := range keep {
		if !IsLoadBearingToken(tok) {
			t.Errorf("IsLoadBearingToken(%q) = false, want true", tok)
		}
	}
	drop := []string{"markdown", "files", "the", "repository", ""}
	for _, tok := range drop {
		if IsLoadBearingToken(tok) {
			t.Errorf("IsLoadBearingToken(%q) = true, want false", tok)
		}
	}
}

func TestContainsQuantitativeFact(t *testing.T) {
	if !ContainsQuantitativeFact("found 160 files") {
		t.Error("expected quantitative fact in numeric sentence")
	}
	if !ContainsQuantitativeFact("see internal/agent/topic.go for details") {
		t.Error("expected quantitative fact in path sentence")
	}
	if ContainsQuantitativeFact("no numbers or paths here at all") {
		t.Error("did not expect a quantitative fact in plain prose")
	}
}

// containsToken reports whether whitespace-token equality holds for want in
// text. SmartCompress joins kept tokens with single spaces, so a kept scalar
// appears as a standalone field.
func containsToken(text, want string) bool {
	for _, tok := range splitFields(text) {
		if tok == want {
			return true
		}
	}
	return false
}
