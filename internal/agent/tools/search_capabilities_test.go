package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// capabilityVecs is the geometry of the test catalog. Each capability points
// along its own axis, so a query vector selects exactly one of them, and a
// query on the last axis is near nothing.
var capabilityVecs = map[string][]float32{
	"slack_post_message\nPost a message to a Slack channel.":                {1, 0, 0, 0},
	"read_mail\nRead the operator's inbox.":                                 {0, 1, 0, 0},
	"jira-tickets\nCreate and update Jira tickets. Uses the Jira REST API.": {0, 0, 1, 0},
}

// textEmbedder is a semantic-mode client that embeds each input text to the
// vector capabilityVecs (or queries) assigns it. Unknown texts embed to the
// unused last axis.
func textEmbedder(t *testing.T, queries map[string][]float32) *llm.EmbeddingClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		data := make([]map[string]any, len(body.Input))
		for i, text := range body.Input {
			vec, ok := capabilityVecs[text]
			if !ok {
				vec, ok = queries[text]
			}
			if !ok {
				vec = []float32{0, 0, 0, 1}
			}
			data[i] = map[string]any{"index": i, "embedding": vec}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return llm.NewEmbeddingClient(&llm.Provider{
		Name: "text", URL: srv.URL, Format: llm.FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m", IsLocal: true,
	})
}

type capabilityFixture struct {
	ctx      context.Context
	tctx     *Context
	observer *capabilityObserver
}

// newCapabilityFixture builds a registry of two tools (slack_post_message on
// the surface, read_mail in the catalog) and a skills table with one DISABLED
// skill, jira-tickets. The tool context is wired the way the loop wires it.
func newCapabilityFixture(t *testing.T, queries map[string][]float32) capabilityFixture {
	t.Helper()
	ec := textEmbedder(t, queries)
	reg := NewRegistry()
	reg.Register(rankFakeTool{name: "slack_post_message", desc: "Post a message to a Slack channel."})
	reg.Register(rankFakeTool{name: "read_mail", desc: "Read the operator's inbox."})
	if err := reg.EmbedDescriptors(context.Background(), ec); err != nil {
		t.Fatalf("embed descriptors: %v", err)
	}

	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills
		    (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json, enabled, risk_level, version, author, registry_source, usage_count)
		  VALUES
		    ('sk-jira', 'jira-tickets', 'structured', 'Create and update Jira tickets. Uses the Jira REST API.', '/tmp/jira.md', 'h1',
		     '[]', '["http_fetch"]', 0, 'Caution', '1.0.0', 'local', 'local', 0)`); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	searcher := CapabilitySearcher{
		Registry:  reg,
		Embedder:  ec,
		OnSurface: func(name string) bool { return name == "slack_post_message" },
		Loadable:  func(string) bool { return true },
	}
	obs := &capabilityObserver{}
	return capabilityFixture{
		ctx:      llm.WithInferenceObserver(context.Background(), obs),
		tctx:     &Context{Store: store, SearchCapabilities: searcher.Search},
		observer: obs,
	}
}

func runCapabilitySearch(t *testing.T, f capabilityFixture, query string) CapabilitySearchResult {
	t.Helper()
	params, _ := json.Marshal(map[string]string{"query": query})
	res, err := (&SearchCapabilitiesTool{}).Execute(f.ctx, string(params), f.tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out CapabilitySearchResult
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
		t.Fatalf("output is not a structured result: %v\n%s", err, res.Output)
	}
	return out
}

// TestSearchCapabilities_DisabledSkillMatchReturnsEnableInstruction is the
// KOP-407 failure: a disabled skill covered the request, the agent could not
// see it, and it asked the operator for an API endpoint instead. A disabled
// match must come back as a skill, marked disabled, with the step that makes
// it usable: the operator enables it by name. The agent cannot do it itself.
func TestSearchCapabilities_DisabledSkillMatchReturnsEnableInstruction(t *testing.T) {
	f := newCapabilityFixture(t, map[string][]float32{"open a jira ticket": {0, 0, 1, 0}})

	out := runCapabilitySearch(t, f, "open a jira ticket")

	if out.Result != CapabilityResultMatched || len(out.Matches) == 0 {
		t.Fatalf("a disabled skill that covers the query must match, got %+v", out)
	}
	m := out.Matches[0]
	if m.Name != "jira-tickets" || m.Kind != CapabilityKindSkill || m.State != CapabilityStateDisabledSkill {
		t.Fatalf("top match must be the disabled jira-tickets skill, got %+v", m)
	}
	if m.EnabledBy != "operator" || !strings.Contains(m.NextStep, "jira-tickets") {
		t.Fatalf("a disabled skill must say the operator enables it, by name; got %+v", m)
	}
	if m.Reaches == "" || m.WhatItDoes == "" {
		t.Fatalf("each match must say what it does and what it reaches, got %+v", m)
	}
}

// TestSearchCapabilities_CatalogToolIsLoadable: a registered tool that is not
// on the surface is not missing. The match must say how to load it, so the
// model does not report it as unavailable.
func TestSearchCapabilities_CatalogToolIsLoadable(t *testing.T) {
	f := newCapabilityFixture(t, map[string][]float32{"check my email": {0, 1, 0, 0}})

	m := runCapabilitySearch(t, f, "check my email").Matches[0]

	if m.Name != "read_mail" || m.Kind != CapabilityKindTool || m.State != CapabilityStateLoadable {
		t.Fatalf("catalog tool must match as loadable, got %+v", m)
	}
	if !strings.Contains(m.NextStep, RequestToolsName) || !strings.Contains(m.NextStep, "read_mail") {
		t.Fatalf("a loadable tool must name the request_tools step for it, got %q", m.NextStep)
	}
}

// TestSearchCapabilities_NoMatchReturnsPlainStatement: when nothing in the
// catalog is near the query, the result says so plainly and lists nothing. A
// below-floor "best guess" would invite the model to misuse an unrelated tool.
func TestSearchCapabilities_NoMatchReturnsPlainStatement(t *testing.T) {
	f := newCapabilityFixture(t, map[string][]float32{"book a flight": {0, 0, 0, 1}})

	out := runCapabilitySearch(t, f, "book a flight")

	if out.Result != CapabilityResultNoMatch || len(out.Matches) != 0 {
		t.Fatalf("an unrelated query must not match, got %+v", out)
	}
	if out.Statement != CapabilityNoMatchStatement {
		t.Fatalf("no match must carry the plain statement, got %q", out.Statement)
	}
}

// TestSearchCapabilities_CallIsRecordedInTrail (Rule 13): a later "I cannot
// do that" must be traceable to what the search saw. The trail holds the
// query, each match with its score, the scores that lost, and the result.
func TestSearchCapabilities_CallIsRecordedInTrail(t *testing.T) {
	f := newCapabilityFixture(t, map[string][]float32{"open a jira ticket": {0, 0, 1, 0}})

	runCapabilitySearch(t, f, "open a jira ticket")

	ev, ok := f.observer.find("capability_search")
	if !ok {
		t.Fatal("search_capabilities must record a capability_search event")
	}
	if ev.status != CapabilityResultMatched || ev.details["query"] != "open a jira ticket" {
		t.Fatalf("event must carry the result and the query, got %+v", ev)
	}
	matches, _ := ev.details["matches"].([]capabilityTrailMatch)
	if len(matches) == 0 || matches[0].Name != "jira-tickets" || matches[0].Score <= 0 {
		t.Fatalf("event must carry each match with its score, got %+v", ev.details["matches"])
	}
	if considered, _ := ev.details["considered"].([]ScoredTool); len(considered) < 3 {
		t.Fatalf("event must carry the ranked head, losers included, got %+v", ev.details["considered"])
	}
}

// TestSearchCapabilities_FailsLoudWithoutSemanticEmbedder: the embedder is a
// pinned runtime invariant. Without it the search returns an error, never a
// word-matched list and never a false "no match".
func TestSearchCapabilities_FailsLoudWithoutSemanticEmbedder(t *testing.T) {
	f := newCapabilityFixture(t, nil)
	f.tctx.SearchCapabilities = CapabilitySearcher{Registry: NewRegistry()}.Search

	_, err := (&SearchCapabilitiesTool{}).Execute(f.ctx, `{"query":"open a jira ticket"}`, f.tctx)
	if err == nil {
		t.Fatal("no embedder must be a tool error, not a result")
	}
	if ev, ok := f.observer.find("capability_search"); !ok || ev.status != "error" {
		t.Fatalf("the failed search must be in the trail, got %+v", ev)
	}
}

// TestSearchCapabilities_AlwaysOnSurface: the model must be able to search
// before it declines, on every ranked turn. The mandatory floor survives every
// envelope, MaxTools cap and read-only filter, and the pin keeps it in the
// pruner's base. It is capability inventory, so read-only turns keep it.
func TestSearchCapabilities_AlwaysOnSurface(t *testing.T) {
	if !containsName(MandatoryToolFloor(), SearchCapabilitiesName) {
		t.Fatalf("%s must be on the mandatory floor, got %v", SearchCapabilitiesName, MandatoryToolFloor())
	}
	if !containsName(DefaultToolSearchConfig().AlwaysInclude, SearchCapabilitiesName) {
		t.Fatalf("%s must be pinned in DefaultToolSearchConfig", SearchCapabilitiesName)
	}
	if !containsName(core.DefaultConfig().ToolSearch.AlwaysInclude, SearchCapabilitiesName) {
		t.Fatalf("%s must be pinned in the core defaults", SearchCapabilitiesName)
	}
	if got := OperationClassForName(SearchCapabilitiesName); got != OperationCapabilityInventory {
		t.Fatalf("%s must classify as capability inventory, got %q", SearchCapabilitiesName, got)
	}
}

type capabilityEvent struct {
	status  string
	details map[string]any
}

type capabilityObserver struct {
	mu     sync.Mutex
	events map[string]capabilityEvent
}

func (o *capabilityObserver) RecordEvent(eventType, status, _, _ string, details map[string]any) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.events == nil {
		o.events = map[string]capabilityEvent{}
	}
	o.events[eventType] = capabilityEvent{status: status, details: details}
	return eventType
}

func (o *capabilityObserver) RecordTimedEvent(eventType, status, a, b string, _ time.Time, _ string, details map[string]any) string {
	return o.RecordEvent(eventType, status, a, b, details)
}
func (o *capabilityObserver) SetSummaryField(string, any)         {}
func (o *capabilityObserver) IncrementSummaryCounter(string, int) {}

func (o *capabilityObserver) find(eventType string) (capabilityEvent, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ev, ok := o.events[eventType]
	return ev, ok
}
