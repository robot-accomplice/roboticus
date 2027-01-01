package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

type recordingObserver struct {
	summary  map[string]any
	counters map[string]int
	events   []observerEvent
}

func TestClassifyInferenceError_ActionableProviderBoundaryReasons(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantCode  string
		wantCause string
	}{
		{
			name:      "deepseek reasoning replay is request contract",
			err:       errors.New(`provider deepseek returned 400: {"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API.","type":"invalid_request_error"}}`),
			wantCode:  "invalid_request",
			wantCause: "provider_contract_rejected",
		},
		{
			name:      "openrouter function schema rejection is request contract",
			err:       errors.New(`provider openrouter returned 400: {"error":{"message":"Provider returned error","metadata":{"raw":"{\"error\":{\"message\":\"Invalid schema for function 'cron': schema must have type 'object' and not have 'oneOf'/'anyOf'/'allOf'/'enum'/'not' at the top level.\",\"type\":\"invalid_request_error\",\"param\":\"tools[5].function.parameters\",\"code\":\"invalid_function_parameters\"}}"}}}`),
			wantCode:  "invalid_request",
			wantCause: "provider_contract_rejected",
		},
		{
			name:      "no providers available is selection",
			err:       errors.New("llm error: all providers failed: llm error: no providers available"),
			wantCode:  "provider_selection_failure",
			wantCause: "provider_selection_blocked",
		},
		{
			name:      "quota body is credit exhausted",
			err:       errors.New(`provider moonshot returned 500: {"error":{"message":"no tokens left"}}`),
			wantCode:  "provider_credit_exhausted",
			wantCause: "provider_credit_exhausted",
		},
		{
			name:      "provider auth rejection is access failure",
			err:       coreErrUnauthorized(`provider deepseek: Authentication Fails (governor)`),
			wantCode:  "provider_authentication_failure",
			wantCause: "provider_access_rejected",
		},
		{
			name:      "provider circuit breaker open is breaker state",
			err:       errors.New("llm error: all providers failed: llm error: provider deepseek circuit breaker open"),
			wantCode:  "provider_circuit_open",
			wantCause: "provider_circuit_breaker_open",
		},
		{
			name:      "opaque internal error is server error",
			err:       errors.New("provider ollama returned 500: internal error"),
			wantCode:  "provider_server_error",
			wantCause: "provider_boundary_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCode, _ := classifyInferenceError(tc.err)
			if gotCode != tc.wantCode {
				t.Fatalf("classifyInferenceError() code = %q, want %q", gotCode, tc.wantCode)
			}
			gotCause := inferPrimaryDiagnosis(gotCode)
			if gotCause != tc.wantCause {
				t.Fatalf("inferPrimaryDiagnosis() = %q, want %q", gotCause, tc.wantCause)
			}
		})
	}
}

func coreErrUnauthorized(message string) error {
	return core.NewError(core.ErrUnauthorized, message)
}

type observerEvent struct {
	eventType string
	status    string
	details   map[string]any
}

func newRecordingObserver() *recordingObserver {
	return &recordingObserver{
		summary:  make(map[string]any),
		counters: make(map[string]int),
	}
}

func (r *recordingObserver) RecordEvent(eventType, status, _, _ string, details map[string]any) string {
	r.events = append(r.events, observerEvent{eventType: eventType, status: status, details: details})
	return eventType
}

func (r *recordingObserver) RecordTimedEvent(eventType, status, _, _ string, _ time.Time, _ string, details map[string]any) string {
	r.events = append(r.events, observerEvent{eventType: eventType, status: status, details: details})
	return eventType
}

func (r *recordingObserver) SetSummaryField(key string, value any) {
	r.summary[key] = value
}

func (r *recordingObserver) IncrementSummaryCounter(key string, delta int) {
	r.counters[key] += delta
}

type recordingHTTPDoer struct {
	statusCode int
	body       string
	requests   []*http.Request
}

func (r *recordingHTTPDoer) Do(req *http.Request) (*http.Response, error) {
	r.requests = append(r.requests, req)
	return &http.Response{
		StatusCode: r.statusCode,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
	}, nil
}

func TestServiceComplete_ObserverCapturesFallbackDiagnostics(t *testing.T) {
	failClient, _ := NewClientWithHTTP(&Provider{
		Name: "primary", URL: "http://fail", Format: FormatOpenAI,
	}, &mockHTTP{err: context.DeadlineExceeded})
	successClient, _ := NewClientWithHTTP(&Provider{
		Name: "fallback", URL: "http://ok", Format: FormatOpenAI,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"fb","model":"fallback-model","choices":[{"message":{"content":"fallback response"},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":9}}`,
	})

	svc, _ := NewService(ServiceConfig{
		Primary:   "primary",
		Fallbacks: []string{"fallback"},
	}, nil)
	svc.providers["primary"] = failClient
	svc.providers["fallback"] = successClient

	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)
	resp, err := svc.Complete(ctx, &Request{
		Model:          "gpt-4",
		Messages:       []Message{{Role: "user", Content: "what happened during /breaker?"}},
		Tools:          []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "list_directory"}}},
		TurnWeight:     "heavy",
		TaskIntent:     "code",
		TaskComplexity: "complex",
		IntentClass:    IntentCoding.String(),
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response")
	}
	if got := obs.counters["inference_attempts"]; got != 2 {
		t.Fatalf("inference_attempts = %d, want 2", got)
	}
	if got := obs.counters["fallback_count"]; got != 1 {
		t.Fatalf("fallback_count = %d, want 1", got)
	}
	if got := obs.summary["final_provider"]; got != "fallback" {
		t.Fatalf("final_provider = %v, want fallback", got)
	}
	// final_model reports the CATALOG name the route asked for, not the name the
	// server echoes back. Commit 5973a186 made the requested model authoritative in
	// unmarshalResponse, because local llama.cpp servers echo the on-disk gguf path.
	// Both candidates here ask for "gpt-4", so the model name can no longer tell the
	// two routes apart. The fallback delivery is proven by final_provider and by the
	// delivered content below.
	if got := obs.summary["final_model"]; got != "gpt-4" {
		t.Fatalf("final_model = %v, want gpt-4", got)
	}
	if resp.Content != "fallback response" {
		t.Fatalf("content = %q, want the fallback answer", resp.Content)
	}
	if got := obs.summary["resource_pressure"]; got != "high" {
		t.Fatalf("resource_pressure = %v, want high", got)
	}
	if got := obs.summary["primary_diagnosis"]; got != "local_model_resource_instability" {
		t.Fatalf("primary_diagnosis = %v, want local_model_resource_instability", got)
	}

	requiredEvents := map[string]bool{
		"routing_chain_built":    false,
		"model_attempt_started":  false,
		"model_attempt_finished": false,
		"fallback_triggered":     false,
	}
	for _, ev := range obs.events {
		if _, ok := requiredEvents[ev.eventType]; ok {
			requiredEvents[ev.eventType] = true
		}
		if ev.eventType == "routing_chain_built" {
			if got := ev.details["task_intent"]; got != "code" {
				t.Fatalf("routing task_intent = %v, want code", got)
			}
			if got := ev.details["task_complexity"]; got != "complex" {
				t.Fatalf("routing task_complexity = %v, want complex", got)
			}
			if got := ev.details["intent_class"]; got != IntentToolUse.String() {
				t.Fatalf("routing intent_class = %v, want %q", got, IntentToolUse.String())
			}
			if got := ev.details["complexity_source"]; got != "pipeline_task_complexity" {
				t.Fatalf("complexity_source = %v, want pipeline_task_complexity", got)
			}
		}
	}
	for eventType, seen := range requiredEvents {
		if !seen {
			t.Fatalf("expected event %q to be recorded", eventType)
		}
	}
}

func TestServiceComplete_ObserverCapturesProviderEnvelopesAndNormalization(t *testing.T) {
	doer := &recordingHTTPDoer{
		statusCode: 200,
		body:       `{"id":"ok","model":"gemma4","choices":[{"message":{"content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":4}}`,
	}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOllama, IsLocal: true,
	}, doer)

	svc, _ := NewService(ServiceConfig{
		Primary: "ollama/gemma4",
	}, nil)
	svc.providers["ollama"] = client

	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)
	_, err := svc.Complete(ctx, &Request{
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "obsidian_write", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "write the note"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID: "call_1", Type: "function",
				Function: ToolCallFunc{Name: "obsidian_write", Arguments: `{"path":"note.md","content":"# Note"}`},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "obsidian_write", Content: "wrote 6 bytes"},
		},
		Model: "ollama/gemma4",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	var startEvent, finishEvent *observerEvent
	for i := range obs.events {
		switch obs.events[i].eventType {
		case "model_attempt_started":
			startEvent = &obs.events[i]
		case "model_attempt_finished":
			finishEvent = &obs.events[i]
		}
	}
	if startEvent == nil || finishEvent == nil {
		t.Fatalf("expected model attempt events, got %+v", obs.events)
	}
	if got := startEvent.details["tool_message_transformer"]; got != "ollama_tool_messages" {
		t.Fatalf("tool_message_transformer = %v, want ollama_tool_messages", got)
	}
	if got := startEvent.details["tool_message_disposition"]; got != string(ToolMessageQualifiedTransform) {
		t.Fatalf("tool_message_disposition = %v", got)
	}
	reqJSON, _ := startEvent.details["provider_request_json"].(string)
	// FormatOllama targets /v1/chat/completions, so the tool-result message uses
	// the OpenAI-compatible tool_call_id shape, not the ollama-native tool_name.
	// The SHAPE is what this asserts (tool_call_id key present, never native tool_name). The id VALUE
	// is conformed to 9-char alphanumeric at the provider boundary, so matching a fixture literal
	// would test the fixture rather than the contract.
	if !strings.Contains(reqJSON, `"tool_call_id":"`) {
		t.Fatalf("provider_request_json missing OpenAI-compat tool_call_id shape: %s", reqJSON)
	}
	if strings.Contains(reqJSON, `"tool_name"`) {
		t.Fatalf("provider_request_json should not carry native ollama tool_name: %s", reqJSON)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(reqJSON), &payload); err != nil {
		t.Fatalf("provider_request_json did not unmarshal: %v", err)
	}
	msgs := payload["messages"].([]any)
	assistant := msgs[1].(map[string]any)
	toolCalls := assistant["tool_calls"].([]any)
	function := toolCalls[0].(map[string]any)["function"].(map[string]any)
	// FormatOllama targets the OpenAI-compatible /v1/chat/completions endpoint
	// (client_url.go), which requires function.arguments as a JSON STRING.
	args, ok := function["arguments"].(string)
	if !ok {
		t.Fatalf("ollama arguments = %T, want string: %s", function["arguments"], reqJSON)
	}
	var parsedArgs map[string]any
	if err := json.Unmarshal([]byte(args), &parsedArgs); err != nil {
		t.Fatalf("ollama arguments string did not parse as JSON object: %v (%q)", err, args)
	}
	if parsedArgs["path"] != "note.md" || parsedArgs["content"] != "# Note" {
		t.Fatalf("provider_request_json ollama arguments payload = %q", args)
	}
	respJSON, _ := finishEvent.details["provider_response_json"].(string)
	if !strings.Contains(respJSON, `"model":"gemma4"`) {
		t.Fatalf("provider_response_json = %s", respJSON)
	}
}

func TestServiceComplete_RoutingChainEventCarriesCapabilityEvidence(t *testing.T) {
	moonshotClient, _ := NewClientWithHTTP(&Provider{
		Name: "moonshot", URL: "http://moonshot", Format: FormatOpenAI,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"kimi-k2","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":32,"completion_tokens":7}}`,
	})
	ollamaClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI, IsLocal: true,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"phi4-mini","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":32,"completion_tokens":7}}`,
	})
	openrouterClient, _ := NewClientWithHTTP(&Provider{
		Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"new-hotness","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":32,"completion_tokens":7}}`,
	})

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{
			{Name: "moonshot", URL: "http://moonshot", Format: FormatOpenAI},
			{Name: "ollama", URL: "http://ollama", Format: FormatOpenAI, IsLocal: true},
			{Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI},
		},
		Primary:       "moonshot/kimi-k2",
		Fallbacks:     []string{"ollama/phi4-mini", "openrouter/new-hotness"},
		ToolBlocklist: []string{"phi4-mini"},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.providers["moonshot"] = moonshotClient
	svc.providers["ollama"] = ollamaClient
	svc.providers["openrouter"] = openrouterClient

	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)
	resp, err := svc.Complete(ctx, &Request{
		Messages:       []Message{{Role: "user", Content: "Use a tool to inspect the vault and report back."}},
		Tools:          []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "obsidian_write"}}},
		TurnWeight:     "standard",
		TaskIntent:     "task",
		TaskComplexity: "moderate",
		IntentClass:    IntentToolUse.String(),
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response")
	}

	var routingEvent *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "routing_chain_built" {
			routingEvent = &obs.events[i]
			break
		}
	}
	if routingEvent == nil {
		t.Fatal("expected routing_chain_built event")
	}
	if got := routingEvent.details["request_eligible_candidates"]; got == nil {
		t.Fatal("expected request_eligible_candidates in routing_chain_built details")
	}
	var firstExcluded map[string]any
	switch raw := routingEvent.details["excluded_candidates"].(type) {
	case []map[string]any:
		if len(raw) == 0 {
			t.Fatalf("excluded_candidates = %v, want at least one item", routingEvent.details["excluded_candidates"])
		}
		firstExcluded = raw[0]
	case []any:
		if len(raw) == 0 {
			t.Fatalf("excluded_candidates = %v, want at least one item", routingEvent.details["excluded_candidates"])
		}
		var ok bool
		firstExcluded, ok = raw[0].(map[string]any)
		if !ok {
			t.Fatalf("first excluded candidate = %T, want map[string]any", raw[0])
		}
	default:
		t.Fatalf("excluded_candidates = %T, want slice", routingEvent.details["excluded_candidates"])
	}
	if firstExcluded["model"] != "ollama/phi4-mini" {
		t.Fatalf("excluded model = %v, want ollama/phi4-mini", firstExcluded["model"])
	}
	if got := routingEvent.details["ignored_for_missing_capability_evidence"]; got == nil {
		t.Fatal("expected ignored_for_missing_capability_evidence in routing_chain_built details")
	}
	suggestion, _ := routingEvent.details["capability_evidence_recommendation"].(string)
	if !strings.Contains(suggestion, "have no runtime evidence yet for "+IntentToolUse.String()) {
		t.Fatalf("capability_evidence_recommendation = %q", suggestion)
	}
}
