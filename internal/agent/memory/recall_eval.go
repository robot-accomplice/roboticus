package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// WHY. The dreaming plan judges memory work by a learning curve: does the agent recall more of
// what it was told, week over week (docs/design/dreaming-plan.md, phase 0). A recall evaluation
// asks retrieval a set of questions whose answers the principal stated earlier, and counts how
// many answers reach the memory band. Retrieval only reads, so it can run against a live store.

// RecallCase is one question and the text that shows its answer reached the band. Any one of
// Expect is enough; the match ignores case.
type RecallCase struct {
	ID     string   `json:"id"`
	Query  string   `json:"query"`
	Expect []string `json:"expect"`
}

// RecallResult is the outcome of one case. Tier is the tier of the first band item that holds
// the answer, when the item preview shows it.
type RecallResult struct {
	ID     string `json:"id"`
	Hit    bool   `json:"hit"`
	Tier   string `json:"tier,omitempty"`
	Tokens int    `json:"band_tokens"`
}

// RecallScore is one point on the learning curve.
type RecallScore struct {
	At      time.Time      `json:"at"`
	Cases   int            `json:"cases"`
	Hits    int            `json:"hits"`
	Recall  float64        `json:"recall"`
	Budget  int            `json:"budget_tokens"`
	Results []RecallResult `json:"results"`
}

// LoadRecallCases reads a JSON array of cases.
func LoadRecallCases(path string) ([]RecallCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cases []RecallCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("recall cases %s: %w", path, err)
	}
	return cases, nil
}

// EvaluateRecall runs each case through the same retrieval a turn uses, with the given budget.
// RecallRetriever is the retrieval a turn calls (pipeline.MemoryRetriever has the same shape).
type RecallRetriever interface {
	Retrieve(ctx context.Context, sessionID, query string, budget int) string
}

// RecallEvalSession is the session id the evaluation asks from. It has no working memory, so the
// band holds only what a new session would get.
const RecallEvalSession = "recall-eval"

func EvaluateRecall(ctx context.Context, mr RecallRetriever, sessionID string, cases []RecallCase, budget int) RecallScore {
	score := RecallScore{At: time.Now().UTC(), Cases: len(cases), Budget: budget}
	for _, c := range cases {
		tracer := &bandCapture{}
		text := strings.ToLower(mr.Retrieve(WithRetrievalTracer(ctx, tracer), sessionID, c.Query, budget))
		res := RecallResult{ID: c.ID, Tokens: tracer.band.Tokens}
		for _, want := range c.Expect {
			w := strings.ToLower(want)
			if w == "" || !strings.Contains(text, w) {
				continue
			}
			res.Hit = true
			for _, it := range tracer.band.Items {
				if strings.Contains(strings.ToLower(it.Preview), w) {
					res.Tier = it.Tier
					break
				}
			}
			break
		}
		if res.Hit {
			score.Hits++
		}
		score.Results = append(score.Results, res)
	}
	if score.Cases > 0 {
		score.Recall = float64(score.Hits) / float64(score.Cases)
	}
	return score
}

// bandCapture keeps the band annotation and drops the others.
type bandCapture struct{ band RetrievalBand }

func (b *bandCapture) Annotate(key string, value any) {
	if band, ok := value.(RetrievalBand); ok && key == RetrievalBandKey {
		b.band = band
	}
}
