package littlelamb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func toolDefs(names ...string) []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(names))
	for _, n := range names {
		defs = append(defs, llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: n}})
	}
	return defs
}

// (a) The discriminated union must pin EXACTLY the offered tool names PLUS the
// DIRECT_ANSWER sentinel, one per branch. The tool names are the load-bearing
// constraint that stops the model naming an off-surface tool; DIRECT_ANSWER is what
// lets it DECLINE a tool instead of being forced to fabricate one. If the tool portion
// drifts the router could dispatch a tool the agent never offered; if the sentinel is
// missing a conversational turn gets force-tooled.
func TestToolCallJSONSchema_EnumIsToolNamesPlusDirectAnswer(t *testing.T) {
	tools := toolDefs("read_memory", "web_read", "execute_directly")
	schema := toolCallJSONSchema(tools)

	branches, _ := schema["oneOf"].([]any)
	var got []any
	for _, b := range branches {
		bm, _ := b.(map[string]any)
		props, _ := bm["properties"].(map[string]any)
		name, _ := props["name"].(map[string]any)
		enum, _ := name["enum"].([]any)
		if len(enum) != 1 {
			t.Fatalf("each branch must pin exactly one name, got %v", enum)
		}
		got = append(got, enum[0])
		if name["type"] != "string" {
			t.Errorf("branch name.type = %v, want string", name["type"])
		}
		if req, _ := bm["required"].([]any); !reflect.DeepEqual(req, []any{"name", "arguments"}) {
			t.Errorf("branch required = %v, want [name arguments]", req)
		}
	}
	want := []any{"read_memory", "web_read", "execute_directly", DirectAnswerAction}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pinned names = %v, want %v", got, want)
	}
}

// (a2) Phase B: each branch constrains `arguments` to THAT tool's parameter schema,
// so a forced call carries valid arguments (not just a valid name). A tool with no
// schema falls open to {type:object} for its branch only (fail-open per branch — one
// bad schema never disables the whole grammar).
func TestToolCallJSONSchema_ConstrainsArgumentsPerTool(t *testing.T) {
	tools := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{
			Name:       "read_file",
			Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "web_read"}}, // no schema -> fail-open branch
	}
	branches, _ := toolCallJSONSchema(tools)["oneOf"].([]any)
	if len(branches) != 3 { // 2 tools + DIRECT_ANSWER
		t.Fatalf("oneOf branches = %d, want 3", len(branches))
	}

	// read_file: its required-arg constraint must survive into the branch.
	b0, _ := branches[0].(map[string]any)
	p0, _ := b0["properties"].(map[string]any)
	args0, _ := p0["arguments"].(map[string]any)
	if req, _ := args0["required"].([]any); !reflect.DeepEqual(req, []any{"path"}) {
		t.Fatalf("read_file arguments.required = %v, want [path] (per-tool arg constraint)", args0["required"])
	}

	// web_read: no schema -> open object, and must not invent properties.
	b1, _ := branches[1].(map[string]any)
	p1, _ := b1["properties"].(map[string]any)
	args1, _ := p1["arguments"].(map[string]any)
	if args1["type"] != "object" {
		t.Fatalf("web_read arguments should fall open to {type:object}, got %v", args1)
	}
	if _, hasProps := args1["properties"]; hasProps {
		t.Fatalf("web_read (no schema) must not invent properties: %v", args1)
	}

	// DIRECT_ANSWER: sentinel branch with open args.
	last, _ := branches[2].(map[string]any)
	lp, _ := last["properties"].(map[string]any)
	ln, _ := lp["name"].(map[string]any)
	if enum, _ := ln["enum"].([]any); !reflect.DeepEqual(enum, []any{DirectAnswerAction}) {
		t.Fatalf("last branch must be DIRECT_ANSWER, got %v", ln["enum"])
	}
}

// (b) Disabled or empty-tools MUST short-circuit to DecisionFallThrough WITHOUT
// any HTTP — the router is opt-in and never reaches out when there is nothing to
// decide. The unreachable base URL proves no request is attempted: a real call
// would error, not return a clean fall-through.
func TestRoute_DisabledOrEmpty_NoHTTP(t *testing.T) {
	unreachable := "http://127.0.0.1:0"
	tools := toolDefs("web_read")

	cases := []struct {
		name   string
		caller *ConstrainedCaller
		tools  []llm.ToolDef
	}{
		{"disabled", New(unreachable, false), tools},
		{"nil-caller", nil, tools},
		{"empty-tools", New(unreachable, true), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision, got, err := tc.caller.Route(context.Background(), "do a thing", "a draft reply", tc.tools)
			if decision != DecisionFallThrough || err != nil {
				t.Fatalf("got (%v, %+v, %v); want (DecisionFallThrough, zero, nil)", decision, got, err)
			}
		})
	}
}

// (c) Against a stub /completion server returning a valid forced call, the router
// must produce DecisionToolCall + the canonical llm.ToolCall — proving the real
// /completion request shape (prompt + json_schema) and the content-parse path.
func TestRoute_StubServer_ValidCall(t *testing.T) {
	var gotBody completionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/completion" {
			t.Errorf("path = %q, want /completion", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		// The constrained output is returned as a JSON string in `content`.
		_ = json.NewEncoder(w).Encode(completionResponse{
			Content: `{"name":"web_read","arguments":{"url":"https://x"}}`,
		})
	}))
	defer srv.Close()

	caller := New(srv.URL, true)
	decision, got, err := caller.Route(context.Background(), "open https://x", "I can't open that link.", toolDefs("web_read", "read_memory"))
	if err != nil || decision != DecisionToolCall {
		t.Fatalf("Route = (%v, %+v, %v); want a DecisionToolCall", decision, got, err)
	}
	if got.Function.Name != "web_read" {
		t.Errorf("name = %q, want web_read", got.Function.Name)
	}
	if got.Type != "function" {
		t.Errorf("type = %q, want function", got.Type)
	}
	if got.Function.Arguments != `{"url":"https://x"}` {
		t.Errorf("arguments = %q", got.Function.Arguments)
	}
	// Request shape: the json_schema constraint and the user message must be sent.
	if gotBody.JSONSchema == nil {
		t.Error("request omitted json_schema")
	}
	if gotBody.NPredict != nPredict {
		t.Errorf("n_predict = %d, want %d", gotBody.NPredict, nPredict)
	}
	// ABORT #1: the forced call must carry the lower-trust "text_" provenance so the
	// recovered-call exfiltration guard (RecoveredFromText -> blockRecoveredExfilComposition)
	// runs on it. Without the prefix the guard silently skipped every grammar-forced call.
	if !got.RecoveredFromText() {
		t.Errorf("forced call ID %q must be text-provenance (RecoveredFromText) so the exfil guard covers it", got.ID)
	}
}

// (d) When the router selects DIRECT_ANSWER it MUST return DecisionDirectAnswer
// with NO tool call — this is what stops a conversational / no-tool-needed turn
// from being force-tooled (the over-fire the backstop had before Phase A). If this
// regresses, a plain "hello" gets a spurious tool call.
func TestRoute_DirectAnswer_NoToolForced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(completionResponse{
			Content: `{"name":"DIRECT_ANSWER","arguments":{}}`,
		})
	}))
	defer srv.Close()

	caller := New(srv.URL, true)
	decision, got, err := caller.Route(context.Background(), "hello there", "Hi! How can I help?", toolDefs("web_read", "read_memory"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision != DecisionDirectAnswer {
		t.Fatalf("decision = %v, want DecisionDirectAnswer", decision)
	}
	if got.Function.Name != "" {
		t.Errorf("expected no tool call, got %q", got.Function.Name)
	}
}

// (e) Go-side defense in depth: even if the server returns a name NOT in the
// offered set (and not the sentinel), the router MUST fall through rather than
// dispatch an off-surface tool. Guards against a build that ignored the enum.
func TestRoute_RejectsUnknownToolName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(completionResponse{
			Content: `{"name":"rm_minus_rf","arguments":{}}`,
		})
	}))
	defer srv.Close()

	caller := New(srv.URL, true)
	decision, got, err := caller.Route(context.Background(), "delete everything", "Sure.", toolDefs("web_read"))
	if decision == DecisionToolCall {
		t.Fatalf("dispatched off-surface tool; want fall-through. got %+v", got)
	}
	if err == nil {
		t.Fatal("want an error for off-surface tool name, got nil")
	}
}

// (f) v1.3.10 context-aware grounding: the router prompt MUST carry the reply the
// assistant already drafted. That draft is what lets the router keep an adequate
// direct answer ("Paris") instead of force-tooling a context-answerable turn — the
// v1.3.9 root cause (LittleLamb saw only the bare user message and over-forced tools,
// which drove the capability-denials and memory-dumps on the local model). If this
// regresses to a message-only prompt, that over-fire returns.
func TestRoute_PromptIncludesAssistantDraft(t *testing.T) {
	var gotBody completionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(completionResponse{Content: `{"name":"DIRECT_ANSWER","arguments":{}}`})
	}))
	defer srv.Close()

	caller := New(srv.URL, true)
	draft := "The capital of France is Paris."
	if _, _, err := caller.Route(context.Background(), "capital of France?", draft, toolDefs("web_read")); err != nil {
		t.Fatalf("Route error: %v", err)
	}
	if !strings.Contains(gotBody.Prompt, draft) {
		t.Fatalf("router prompt omitted the assistant draft (context-blind); got prompt:\n%s", gotBody.Prompt)
	}
}
