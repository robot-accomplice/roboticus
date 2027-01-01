package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"
)

type recordingInferenceObserver struct {
	events   []recordedObsEvent
	counters map[string]int
}

type recordedObsEvent struct {
	kind    string
	level   string
	details map[string]any
}

func (r *recordingInferenceObserver) RecordEvent(kind, level, _, _ string, details map[string]any) string {
	r.events = append(r.events, recordedObsEvent{kind: kind, level: level, details: details})
	return ""
}
func (r *recordingInferenceObserver) RecordTimedEvent(kind, level, _, _ string, _ time.Time, _ string, details map[string]any) string {
	r.events = append(r.events, recordedObsEvent{kind: kind, level: level, details: details})
	return ""
}
func (r *recordingInferenceObserver) SetSummaryField(string, any) {}
func (r *recordingInferenceObserver) IncrementSummaryCounter(key string, delta int) {
	if r.counters == nil {
		r.counters = make(map[string]int)
	}
	r.counters[key] += delta
}

// TestEvictionRegret_RecordsDiagnosticWhenCompactedToolResultRefetched verifies
// KOP-179 Instrument 1: when a compacted tool-result stub is sent to the model
// and the model later re-fetches that exact tool_call_id via recall_memory, a
// context_eviction_regret diagnostic event is recorded; non-evicted calls do not
// emit false regret signals.
func TestEvictionRegret_RecordsDiagnosticWhenCompactedToolResultRefetched(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{})
	obs := &recordingInferenceObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	req := &llm.Request{
		Messages: []llm.Message{
			{
				Role:       "tool",
				ToolCallID: "call-evicted-1",
				Name:       "read_file",
				Content:    `[Earlier read_file succeeded. Its output was removed to stay within the context window. Call recall_memory with tool_call_id "call-evicted-1" to inspect the full output.]`,
			},
			{
				Role:       "tool",
				ToolCallID: "call-intact-2",
				Name:       "list_directory",
				Content:    "README.md\nmain.go",
			},
		},
	}
	loop.recordRequestToolResultStubs(ctx, 2, req)

	// Re-fetching an intact (non-evicted) tool_call_id must NOT emit regret.
	loop.recordEvictionRegretIfMatched(ctx, "recall_memory", `{"tool_call_id":"call-intact-2"}`)
	for _, ev := range obs.events {
		if ev.kind == "context_eviction_regret" {
			t.Fatalf("unexpected context_eviction_regret for non-evicted tool_call_id: %+v", ev)
		}
	}

	// Re-fetching the compacted tool_call_id MUST emit context_eviction_regret.
	loop.recordEvictionRegretIfMatched(ctx, "recall_memory", `{"tool_call_id":"call-evicted-1"}`)
	found := false
	for _, ev := range obs.events {
		if ev.kind == "context_eviction_regret" {
			found = true
			if ev.details["evicted_tool_call_id"] != "call-evicted-1" || ev.details["evicted_tool_name"] != "read_file" {
				t.Fatalf("unexpected regret details: %+v", ev.details)
			}
		}
	}
	if !found {
		t.Fatal("expected context_eviction_regret event when compacted tool result was re-fetched")
	}
}

// TestContextAdmissionInverseSoak_LoadBearingFactsSurvive verifies KOP-179
// Instrument 2: mirrors answer_fidelity_soak_test.go one stage earlier on the
// input side. A battery of turns with known load-bearing facts is driven
// through the real ContextBuilder under realistic budget pressure; every
// load-bearing fact must survive into the assembled llm.Request and be
// accounted for by RequestContextFootprint.
func TestContextAdmissionInverseSoak_LoadBearingFactsSurvive(t *testing.T) {
	type scenario struct {
		name              string
		windowTokens      int
		memoryContext     string
		setup             func(sess *Session)
		overlay           []string
		mustSurviveTokens []string
	}

	scenarios := []scenario{
		{
			name:         "current user constraint survives heavy prior history",
			windowTokens: 8192,
			setup: func(sess *Session) {
				for i := 0; i < 12; i++ {
					sess.AddUserMessage("Earlier unrelated discussion turn " + strings.Repeat("background detail ", 25))
					sess.AddAssistantMessage("Acknowledged earlier turn "+strings.Repeat("summary text ", 25), nil)
				}
				sess.AddUserMessage("Generate the release checklist and include invariant INV-9042 verbatim.")
			},
			mustSurviveTokens: []string{"INV-9042", "release checklist"},
		},
		{
			name:         "newest tool result load-bearing head survives budget pressure",
			windowTokens: 8192,
			setup: func(sess *Session) {
				sess.AddUserMessage("Read the production config and report the database port.")
				sess.AddAssistantMessage("Reading config.", []llm.ToolCall{
					{ID: "c-old", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{}`}},
				})
				sess.AddToolResult("c-old", "list_directory", strings.Repeat("subdir/file.txt\n", 120), false)
				sess.AddAssistantMessage("Reading prod.toml.", []llm.ToolCall{
					{ID: "c-new", Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"prod.toml"}`}},
				})
				sess.AddToolResult("c-new", "read_file", "db_port = 5439\n# critical setting\n"+strings.Repeat("comment line\n", 100), false)
			},
			mustSurviveTokens: []string{"db_port = 5439", "Read the production config"},
		},
		{
			name:          "active memory fact survives into assembled request",
			windowTokens:  16384,
			memoryContext: "[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic] Primary deployment region is eu-central-1 with RPO 5m.",
			setup: func(sess *Session) {
				sess.AddUserMessage("Which region do we deploy to and what is our RPO?")
			},
			mustSurviveTokens: []string{"eu-central-1", "RPO 5m"},
		},
		{
			name:         "trailing continuation overlay preserves open issue and remaining work",
			windowTokens: 16384,
			setup: func(sess *Session) {
				sess.AddUserMessage("Write ./report.md with the benchmark findings.")
				sess.AddAssistantMessage("Writing report.", []llm.ToolCall{
					{ID: "c-write", Function: llm.ToolCallFunc{Name: "write_file", Arguments: `{"path":"./report.md"}`}},
				})
				sess.AddToolResult("c-write", "write_file", "Error: disk quota exceeded on /tmp/ws", true)
			},
			overlay: []string{
				"OPEN ISSUES\n- Error: disk quota exceeded on /tmp/ws\n\nREMAINING WORK\nRetry writing ./report.md after freeing space.",
			},
			mustSurviveTokens: []string{"disk quota exceeded", "Retry writing ./report.md"},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			cfg := DefaultContextConfig()
			cfg.ModelContextWindow = sc.windowTokens
			cb := NewContextBuilder(cfg)
			cb.SetSystemPrompt("You are Roboticus, a precise engineering assistant.")
			if sc.memoryContext != "" {
				cb.SetMemory(sc.memoryContext)
			}

			sess := NewSession("soak-"+sc.name, "default", "Roboticus")
			sc.setup(sess)

			var req *llm.Request
			if len(sc.overlay) > 0 {
				req = cb.BuildRequestWithTrailingSystemOverlay(sess, sc.overlay)
			} else {
				req = cb.BuildRequest(sess)
			}

			var assembled strings.Builder
			for _, m := range req.Messages {
				assembled.WriteString(m.Content)
				assembled.WriteByte('\n')
			}
			full := assembled.String()
			for _, token := range sc.mustSurviveTokens {
				if !strings.Contains(full, token) {
					t.Errorf("load-bearing fact %q did not survive context assembly", token)
				}
			}

			fp := llm.RequestContextFootprint(req)
			if fp.UsedTokens <= 0 {
				t.Errorf("ContextFootprint.UsedTokens = %d, want > 0", fp.UsedTokens)
			}
		})
	}
}
