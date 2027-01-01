package productknowledge

import (
	"strings"
	"testing"
)

// An excerpt that stitches together rows from DIFFERENT sections must label each row with the
// section that actually governs it.
//
// THE DEFECT THIS CLOSES (KOP-151 (#388)): the excerpt carried a single heading -- the one nearest above the
// FIRST kept line -- and rendered every later row beneath it, including rows lifted from elsewhere
// in the document after an ellipsis. A query for `providers.format` came back as:
//
//	## `[agent]`: AgentConfig
//	| `log_format` | ... |
//	...
//	| `format` | string | `unset` | ... | `config_models.go:282` |
//
// so the [providers] row was presented as living under [agent]. That is not a cosmetic mislabel.
// The answerer's system prompt teaches the model that a row under heading `[agent]` IS the setting
// `agent.<key>`, so the model reads this evidence, correctly applies the rule it was given, and
// concludes `providers.format` does not exist -- then says so. The refusal was the model obeying a
// correct instruction applied to mislabelled evidence.
//
// This is asserted on the ATTRIBUTION rather than on the answer text because attribution is the
// property the answerer depends on: any row rendered under a heading that does not govern it will
// produce a confidently wrong section, whether the model refuses or invents.
func TestExcerptFor_LabelsEachRowWithItsOwnSection(t *testing.T) {
	raw := strings.Join([]string{
		"## `[agent]`: AgentConfig (`config_types.go:117`)",
		"| `name` | string | `roboticus` | n/a | Agent display name. | `config_types.go:120` |",
		"| `log_format` | string | `console` | n/a | Log output format. | `config_types.go:145` |",
		"",
		"## `[providers.<name>]`: ProviderConfig (`config_models.go:270`)",
		"| `base_url` | string | `unset` | n/a | Provider base URL. | `config_models.go:275` |",
		"| `format` | string | `unset` | n/a | Wire-format id (e.g. openai-compat). | `config_models.go:282` |",
	}, "\n")

	const query = "providers.format"
	got := excerptFor(raw, query, queryTerms(query), 2000)
	if got == "" {
		t.Fatal("no excerpt produced for providers.format")
	}

	formatRow := "| `format` |"
	rowAt := strings.Index(got, formatRow)
	if rowAt < 0 {
		t.Fatalf("the row the question was about is missing from the excerpt:\n%s", got)
	}

	// Whatever heading most recently precedes the format row must be the providers one. Asserting
	// the nearest PRECEDING heading, rather than mere presence of the providers heading anywhere,
	// is what pins the defect: the old output contained both headings but rendered the format row
	// under the wrong one.
	before := got[:rowAt]
	agentAt := strings.LastIndex(before, "`[agent]`")
	providersAt := strings.LastIndex(before, "`[providers")
	if providersAt < 0 {
		t.Errorf("the format row is not labelled with its own section; excerpt:\n%s", got)
	}
	if agentAt > providersAt {
		t.Errorf("the [providers] format row is rendered under the [agent] heading, so a reader "+
			"following the documented \"a row under [X] is X.key\" rule resolves it to agent.format; excerpt:\n%s", got)
	}
}

// The single-section case must keep rendering exactly one heading. The fix labels each contiguous
// group, and a fix that re-emitted the same heading before every row would bloat every excerpt in
// the corpus and crowd out content under the budget.
func TestExcerptFor_DoesNotRepeatOneSectionsHeading(t *testing.T) {
	raw := strings.Join([]string{
		"## `[treasury]`: TreasuryConfig (`config_types.go:308`)",
		"| `daily_cap` | float64 | `2000` | n/a | Daily spend cap. | `config_types.go:310` |",
		"| `daily_transfer_limit` | float64 | `2000` | n/a | Daily transfer limit. | `config_types.go:311` |",
	}, "\n")

	const query = "treasury.daily_cap"
	got := excerptFor(raw, query, queryTerms(query), 2000)
	if n := strings.Count(got, "`[treasury]`"); n != 1 {
		t.Errorf("heading rendered %d times, want exactly 1; excerpt:\n%s", n, got)
	}
}
