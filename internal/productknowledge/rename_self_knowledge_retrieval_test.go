package productknowledge

import (
	"strings"
	"testing"
)

// TestRenamedSelfKnowledgeFactsAreRetrievable verifies KOP-9:
// operator questions about config paths, install URL, and environment variables
// retrieve current Roboticus paths (~/.roboticus, roboticus.toml, ROBOTICUS_*, kopos.ai) from
// the embedded product-knowledge pack — never stale live roboticus instructions
// — and includes a negative control proving unrelated queries do not match.
func TestRenamedSelfKnowledgeFactsAreRetrievable(t *testing.T) {
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatalf("product knowledge service: %v", err)
	}

	positiveCases := []struct {
		name      string
		query     string
		wantAny   []string
		forbidAll []string
	}{
		{
			name:      "config file and directory",
			query:     "where is my config file roboticus.toml config directory",
			wantAny:   []string{"~/.roboticus/roboticus.toml", "roboticus.toml"},
			forbidAll: []string{"~/.roboticus/roboticus.toml", "https://roboticus.ai/install.sh"},
		},
		{
			name:      "installer URL",
			query:     "how do I run the install script Basic Setup",
			wantAny:   []string{"https://kopos.ai/install.sh", "roboticus init"},
			forbidAll: []string{"https://roboticus.ai/install.sh"},
		},
		{
			name:      "environment variables",
			query:     "what environment variable overrides config ROBOTICUS_HOME",
			wantAny:   []string{"ROBOTICUS_"},
			forbidAll: []string{"https://roboticus.ai/install.sh"},
		},
	}

	for _, tc := range positiveCases {
		t.Run(tc.name, func(t *testing.T) {
			summary := svc.SourceSummaryFor(tc.query, 5)
			if strings.TrimSpace(summary) == "" {
				t.Fatalf("empty retrieval summary for %q", tc.query)
			}
			matched := false
			for _, w := range tc.wantAny {
				if strings.Contains(summary, w) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("query %q did not retrieve any of %v; got:\n%s", tc.query, tc.wantAny, summary)
			}
			for _, bad := range tc.forbidAll {
				if strings.Contains(summary, bad) {
					t.Fatalf("query %q retrieved stale live instruction %q", tc.query, bad)
				}
			}
		})
	}

	// Negative control: a nonsense query must not return Roboticus install/config facts.
	neg := svc.SourceSummaryFor("zxqjv_unmatched_control_token_99182", 5)
	if strings.Contains(neg, "https://kopos.ai/install.sh") || strings.Contains(neg, "~/.roboticus/roboticus.toml") {
		t.Fatalf("negative control query unexpectedly returned setup/config passages: %q", neg)
	}
}
