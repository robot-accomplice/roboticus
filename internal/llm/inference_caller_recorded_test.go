package llm

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// The subsystem that DROVE an inference must be recoverable from recorded state,
// not just from a log line.
//
// WHY, from the 2026-08-10 KOP-96 (#330) investigation. The draft-answer judge's calls
// failed and the router walked the fallback chain, so turn_diagnostic_events
// recorded a turn whose route appeared to collapse: primary_diagnosis
// same_route_no_progress_churn, route=deepseek/deepseek-v4-flash, fallbacks=9.
// deepseek was never the problem -- it was never given a live deadline. The only
// thing that said so was a zerolog line, llm_caller=draft_answer_judge, emitted
// by inference_caller_diag.go and written NOWHERE durable.
//
// So the DB, which is the record an operator or a later RCA actually replays,
// could not attribute the failure to the judge at all. Attribution survived only
// because a daemon log happened to be on disk in a scratch directory. That is the
// diagnostic sharing the defect's blind spot, and the RCA is not complete until
// the recorder can see what the log could.
func TestInferenceAttemptEvents_RecordTheDrivingCaller(t *testing.T) {
	client, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ok", Format: FormatOpenAI, IsLocal: true,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"m","choices":[{"message":{"content":"ready"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
	})

	svc, _ := NewService(ServiceConfig{
		Primary:   "ollama/m",
		Providers: []Provider{{Name: "ollama", URL: "http://ok", Format: FormatOpenAI, IsLocal: true}},
	}, nil)
	svc.providers["ollama"] = client

	obs := newRecordingObserver()
	ctx := WithInferenceObserver(core.WithLLMCaller(context.Background(), "draft_answer_judge"), obs)

	if _, err := svc.Complete(ctx, &Request{
		Model:    "ollama/m",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	var sawStart bool
	for _, ev := range obs.events {
		if ev.eventType != "model_attempt_started" {
			continue
		}
		sawStart = true
		got, _ := ev.details["llm_caller"].(string)
		if got != "draft_answer_judge" {
			t.Fatalf("model_attempt_started llm_caller = %q, want %q: an inference driven by a "+
				"subsystem other than the turn itself is indistinguishable in recorded state from "+
				"the turn's own routing collapsing", got, "draft_answer_judge")
		}
	}
	if !sawStart {
		t.Fatal("expected a model_attempt_started event")
	}
}

// An untagged caller records as such rather than as an empty field, so "nothing
// tagged this" is a statement in the record instead of a gap in it.
func TestInferenceAttemptEvents_NameTheUntaggedCaller(t *testing.T) {
	client, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ok", Format: FormatOpenAI, IsLocal: true,
	}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"m","choices":[{"message":{"content":"ready"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
	})

	svc, _ := NewService(ServiceConfig{
		Primary:   "ollama/m",
		Providers: []Provider{{Name: "ollama", URL: "http://ok", Format: FormatOpenAI, IsLocal: true}},
	}, nil)
	svc.providers["ollama"] = client

	obs := newRecordingObserver()
	if _, err := svc.Complete(WithInferenceObserver(context.Background(), obs), &Request{
		Model:    "ollama/m",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	for _, ev := range obs.events {
		if ev.eventType != "model_attempt_started" {
			continue
		}
		if got, _ := ev.details["llm_caller"].(string); got != "untagged" {
			t.Fatalf("model_attempt_started llm_caller = %q, want \"untagged\"", got)
		}
	}
}
