//go:build soak

package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
)

// newSoakIntentClassifier builds the intent classifier on the bundled embedder the product ships.
// The test skips when that embedder is not running (run under `roboticus models embedder-check --hold --`).
func newSoakIntentClassifier(t *testing.T) (*classify.SemanticIntentClassifier, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := llm.ValidateSidecarEmbeddings(ctx, ec); err != nil {
		t.Skipf("bundled embedder unreachable (%v); run under `roboticus models embedder-check --hold --`", err)
	}
	return classify.NewSemanticIntentClassifier(ec), ctx
}

// TestClassifySubgoals_RealEmbedder validates Gate 1 of the pronoun-scramble fix end-to-end
// through the real embedder: conversational/identity subgoals are excluded (SubgoalConversational)
// so they never enter executive state, while genuine task subgoals — including first-person task
// homographs — are retained (SubgoalTask). This is the semantic replacement for the retired
// dropConversationalIdentityGoals phrase denylist.
func TestClassifySubgoals_RealEmbedder(t *testing.T) {
	c, _ := newSoakIntentClassifier(t)
	cases := []struct {
		goal string
		want SubgoalKind
	}{
		{"am I a human operator or a Roboticus agent?", SubgoalConversational}, // the RCA case
		{"am I a person or an AI agent?", SubgoalConversational},
		{"who are you?", SubgoalConversational},
		{"list the files in /tmp", SubgoalTask},
		{"summarize the deployment report", SubgoalTask},
		{"what am I building in this project", SubgoalTask}, // first-person task homograph stays task
		{"deploy the service to production", SubgoalTask},
	}
	for _, tc := range cases {
		got := classifySubgoals(c, []string{tc.goal})[0].Kind
		if got != tc.want {
			t.Errorf("classifySubgoals(%q).Kind = %v, want %v", tc.goal, got, tc.want)
		}
	}
}
