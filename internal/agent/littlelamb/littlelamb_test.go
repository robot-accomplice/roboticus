package littlelamb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// (a) The schema's name enum must be EXACTLY the offered tool names — this is the
// load-bearing P1 constraint that stops the model from naming an off-surface or
// hallucinated tool. If this drifts, the backstop could dispatch a tool the agent
// never offered.
func TestToolCallJSONSchema_EnumIsToolNames(t *testing.T) {
	tools := toolDefs("read_memory", "web_read", "execute_directly")
	schema := toolCallJSONSchema(tools)

	props, _ := schema["properties"].(map[string]any)
	name, _ := props["name"].(map[string]any)
	gotEnum, _ := name["enum"].([]any)

	want := []any{"read_memory", "web_read", "execute_directly"}
	if !reflect.DeepEqual(gotEnum, want) {
		t.Fatalf("enum = %v, want %v", gotEnum, want)
	}
	if name["type"] != "string" {
		t.Errorf("name.type = %v, want string", name["type"])
	}
	req, _ := schema["required"].([]any)
	if !reflect.DeepEqual(req, []any{"name", "arguments"}) {
		t.Errorf("required = %v, want [name arguments]", req)
	}
}

// (b) Disabled or empty-tools MUST short-circuit to (zero,false,nil) WITHOUT any
// HTTP — the backstop is opt-in and never reaches out when there is nothing to
// force. The unreachable base URL proves no request is attempted: a real call
// would error, not return nil.
func TestForceToolCall_DisabledOrEmpty_NoHTTP(t *testing.T) {
	unreachable := "http://127.0.0.1:0"
	tools := toolDefs("web_read")

	cases := []struct {
		name    string
		caller  *ConstrainedCaller
		tools   []llm.ToolDef
		wantNil bool
	}{
		{"disabled", New(unreachable, false), tools, true},
		{"nil-caller", nil, tools, true},
		{"empty-tools", New(unreachable, true), nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := tc.caller.ForceToolCall(context.Background(), "do a thing", tc.tools)
			if ok || err != nil {
				t.Fatalf("got (%+v, %v, %v); want (zero,false,nil)", got, ok, err)
			}
		})
	}
}

// (c) Against a stub /completion server returning a valid forced call, the caller
// must produce the canonical llm.ToolCall — proving the real /completion request
// shape (prompt + json_schema) and the content-parse path.
func TestForceToolCall_StubServer_ValidCall(t *testing.T) {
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
	got, ok, err := caller.ForceToolCall(context.Background(), "open https://x", toolDefs("web_read", "read_memory"))
	if err != nil || !ok {
		t.Fatalf("ForceToolCall = (%+v, %v, %v); want a valid call", got, ok, err)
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
}

// (d) Go-side defense in depth: even if the server returns a name NOT in the
// offered set, the caller MUST reject it rather than dispatch an off-surface tool.
// This guards against a build that ignored the grammar enum.
func TestForceToolCall_RejectsUnknownToolName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(completionResponse{
			Content: `{"name":"rm_minus_rf","arguments":{}}`,
		})
	}))
	defer srv.Close()

	caller := New(srv.URL, true)
	got, ok, err := caller.ForceToolCall(context.Background(), "delete everything", toolDefs("web_read"))
	if ok {
		t.Fatalf("ok = true for off-surface tool; want rejection. got %+v", got)
	}
	if err == nil {
		t.Fatal("want an error for off-surface tool name, got nil")
	}
}
