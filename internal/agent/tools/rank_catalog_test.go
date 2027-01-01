package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/llm"
)

type rankFakeTool struct{ name, desc string }

func (f rankFakeTool) Name() string                     { return f.name }
func (f rankFakeTool) Description() string              { return f.desc }
func (f rankFakeTool) Risk() RiskLevel                  { return RiskSafe }
func (f rankFakeTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{}`) }
func (f rankFakeTool) Execute(context.Context, string, *Context) (*Result, error) {
	return &Result{}, nil
}

// fixedQueryEmbedder returns a semantic-mode client whose every query embeds
// to vec. Descriptor embeddings are set by hand, so the test controls the
// geometry and checks the ranking, not the model.
func fixedQueryEmbedder(t *testing.T, vec []float32) *llm.EmbeddingClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": vec}}})
	}))
	t.Cleanup(srv.Close)
	return llm.NewEmbeddingClient(&llm.Provider{
		Name: "fixed", URL: srv.URL, Format: llm.FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m", IsLocal: true,
	})
}

// slackCatalog mirrors the loyd surface from session eaca08bc (2026-11-18):
// the substring filter for "slack message" returned only search and react,
// because "slack_post_message" does not contain the phrase "slack message".
func slackCatalog(t *testing.T) *Registry {
	t.Helper()
	reg := NewRegistry()
	vecs := map[string][]float32{
		"slack_post_message":    {1, 0, 0},
		"slack_search_messages": {0.6, 0.8, 0},
		"slack_add_reaction":    {0.2, 0, 0.98},
		"read_mail":             {0, 0, 1},
	}
	for _, name := range []string{"read_mail", "slack_add_reaction", "slack_search_messages", "slack_post_message"} {
		reg.Register(rankFakeTool{name: name, desc: name})
	}
	for _, d := range reg.Descriptors() {
		d.Embedding = vecs[d.Name]
	}
	return reg
}

// TestRankCatalog_RanksByMeaningNotSubstring is the loyd Slack failure: the
// model asked get_tool_list for "slack message" and never saw the send tool.
// The ranked catalog must put the tool whose meaning is nearest the query
// first, whatever the words in its name.
func TestRankCatalog_RanksByMeaningNotSubstring(t *testing.T) {
	reg := slackCatalog(t)
	ec := fixedQueryEmbedder(t, []float32{1, 0, 0})

	got, ranked := RankCatalog(context.Background(), reg, ec, "slack message", 3)
	if !ranked {
		t.Fatal("semantic embedder with embedded descriptors must rank")
	}
	if len(got) != 3 {
		t.Fatalf("limit 3, got %d entries: %+v", len(got), got)
	}
	if got[0].Name != "slack_post_message" {
		t.Fatalf("nearest tool must rank first, got %+v", got)
	}
}

// TestRankCatalog_AbstainReturnsFullCatalog: when the embedder cannot give a
// semantic ranking, the model must see every tool. A partial list built from
// words is what hid slack_post_message; the safe default is everything.
func TestRankCatalog_AbstainReturnsFullCatalog(t *testing.T) {
	reg := slackCatalog(t)
	semantic := fixedQueryEmbedder(t, []float32{1, 0, 0})
	cases := []struct {
		name  string
		ec    *llm.EmbeddingClient
		query string
	}{
		{"nil embedder", nil, "slack message"},
		{"ngram fallback embedder", llm.NewEmbeddingClient(nil), "slack message"},
		{"empty query", semantic, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ranked := RankCatalog(context.Background(), reg, tc.ec, tc.query, 1)
			if ranked {
				t.Fatal("abstain must report ranked=false")
			}
			if len(got) != 4 {
				t.Fatalf("abstain must return the full catalog (4), got %d: %+v", len(got), got)
			}
		})
	}
}

// TestRankCatalog_NoDescriptorEmbeddingsAbstains: a query vector alone cannot
// rank tools that were never embedded; every score would be 0 and the order
// would be registration order dressed up as relevance.
func TestRankCatalog_NoDescriptorEmbeddingsAbstains(t *testing.T) {
	reg := NewRegistry()
	reg.Register(rankFakeTool{name: "a", desc: "a"})
	reg.Register(rankFakeTool{name: "b", desc: "b"})
	got, ranked := RankCatalog(context.Background(), reg, fixedQueryEmbedder(t, []float32{1, 0}), "x", 1)
	if ranked || len(got) != 2 {
		t.Fatalf("no descriptor embeddings must abstain with full catalog, got ranked=%v %+v", ranked, got)
	}
}

// KOP-199: ResolveSemanticToolName resolves capability descriptions to the nearest
// embedded tool when similarity clears semanticToolResolveFloor, and abstains below floor.
func TestResolveSemanticToolName(t *testing.T) {
	reg := slackCatalog(t)
	ec := fixedQueryEmbedder(t, []float32{1, 0, 0})

	name, score, ok := ResolveSemanticToolName(context.Background(), reg, ec, "send a slack message")
	if !ok || name != "slack_post_message" || score < semanticToolResolveFloor {
		t.Fatalf("ResolveSemanticToolName = (%q, %.2f, %v), want slack_post_message >= %.2f", name, score, ok, semanticToolResolveFloor)
	}

	// Orthogonal vector: similarity 0 < floor -> must abstain.
	ecLow := fixedQueryEmbedder(t, []float32{0, 1, 0})
	// read_mail=(0,0,1), slack_post_message=(1,0,0), slack_search_messages=(0.6,0.8,0) -> dot 0.8 >= 0.55.
	// Use a 4th orthogonal axis via a 2-tool registry so max cosine is 0.
	reg2 := NewRegistry()
	reg2.Register(rankFakeTool{name: "http_fetch", desc: "fetch web page"})
	reg2.Descriptors()[0].Embedding = []float32{1, 0, 0}
	if got, s, matched := ResolveSemanticToolName(context.Background(), reg2, ecLow, "totally unrelated"); matched {
		t.Fatalf("unrelated query should abstain, got (%q, %.2f)", got, s)
	}
}
