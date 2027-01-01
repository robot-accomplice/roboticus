//go:build p3eval

package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

type p3HTTPExtractor struct {
	endpoint string
}

func (h p3HTTPExtractor) ExtractFacts(ctx context.Context, req FactRequest) (FactCall, error) {
	body := map[string]any{
		"messages": []map[string]string{
			{"role": "system", "content": req.System},
			{"role": "user", "content": req.User},
		},
		"temperature":          0,
		"max_tokens":           req.MaxTokens,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	raw, _ := json.Marshal(body)
	call := FactCall{Model: h.endpoint, Request: string(raw)}
	cctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	hreq, err := http.NewRequestWithContext(cctx, http.MethodPost, h.endpoint, bytes.NewReader(raw))
	if err != nil {
		return call, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return call, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return call, err
	}
	if resp.StatusCode != http.StatusOK {
		return call, fmt.Errorf("status %d: %s", resp.StatusCode, string(reply))
	}
	var cr struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(reply, &cr); err != nil || len(cr.Choices) == 0 {
		return call, fmt.Errorf("no completion in response: %s", string(reply))
	}
	call.Response = cr.Choices[0].Message.Content
	return call, nil
}

func TestP3InspirationEval(t *testing.T) {
	storePath := os.Getenv("ROBOTICUS_P3_STORE")
	endpoint := os.Getenv("ROBOTICUS_P3_ENDPOINT")
	if storePath == "" || endpoint == "" {
		t.Skip("set ROBOTICUS_P3_STORE and ROBOTICUS_P3_ENDPOINT to run live store-copy Phase 3 inspiration eval")
	}

	ctx := context.Background()
	store, err := db.Open(storePath)
	if err != nil {
		t.Fatalf("open store copy: %v", err)
	}
	defer func() { _ = store.Close() }()

	cfg := core.DefaultConfig()
	p := NewConsolidationPipeline()
	p.FactExtractor = p3HTTPExtractor{endpoint: endpoint}
	p.FactExtraction = cfg.Memory.FactExtraction.Settings()
	p.Inspiration = cfg.Memory.Inspiration.Settings()

	repo := db.NewInspirationRepository(store)

	// Pass 1: baseline reflection on real episodes, facts, and open loops.
	start1 := time.Now()
	written1 := p.phaseInspirationReflection(ctx, store)
	dur1 := time.Since(start1)

	ideas1, err := repo.PendingInspirationIdeas(ctx, 20)
	if err != nil {
		t.Fatalf("list ideas pass 1: %v", err)
	}
	t.Logf("P3 pass 1: written=%d total_pending=%d duration_ms=%d", written1, len(ideas1), dur1.Milliseconds())
	for i, idea := range ideas1 {
		t.Logf("  idea[%d] id=%s title=%q next_step=%q evidence=%v rationale=%q",
			i, idea.ID[:8], idea.Title, idea.NextStep, idea.EvidenceRefs, idea.Rationale)
	}

	// Pass 2: reject the first idea with a clear operator reason and re-run reflection to verify feedback loop.
	if len(ideas1) > 0 {
		rejected := ideas1[0]
		if err := repo.DecideIdea(ctx, rejected.ID, "rejected", "Already handled manually; do not suggest this again"); err != nil {
			t.Fatalf("reject idea: %v", err)
		}
		start2 := time.Now()
		written2 := p.phaseInspirationReflection(ctx, store)
		dur2 := time.Since(start2)

		ideas2, err := repo.PendingInspirationIdeas(ctx, 20)
		if err != nil {
			t.Fatalf("list ideas pass 2: %v", err)
		}
		t.Logf("P3 pass 2 (after rejecting %q): written=%d total_pending=%d duration_ms=%d", rejected.Title, written2, len(ideas2), dur2.Milliseconds())
		for i, idea := range ideas2 {
			t.Logf("  idea[%d] id=%s title=%q next_step=%q evidence=%v",
				i, idea.ID[:8], idea.Title, idea.NextStep, idea.EvidenceRefs)
		}
	}
}
