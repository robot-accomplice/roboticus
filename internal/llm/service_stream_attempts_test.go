package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The stream path made model calls that no record saw. On 2026-09-30 a 59-second streamed turn was
// recorded with inference_attempts=0 and an empty final_model, and the RCA could not even say which
// model answered (v1.7.0 RCA, instrumentation gaps). A streamed call must leave the same attempt
// record a completed call does, including the exact request body sent on the wire.

func sseServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func drain(t *testing.T, chunks <-chan StreamChunk, errs <-chan error) (string, error) {
	t.Helper()
	out := ""
	for c := range chunks {
		out += c.Delta
	}
	return out, <-errs
}

func TestService_Stream_RecordsTheModelAttempt(t *testing.T) {
	ts := sseServer(t, 200, "data: {\"choices\":[{\"delta\":{\"content\":\"streamed\"}}]}\n\ndata: [DONE]\n\n")
	client, _ := NewClientWithHTTP(&Provider{Name: "p1", URL: ts.URL, Format: FormatOpenAI}, ts.Client())
	svc, _ := NewService(ServiceConfig{Primary: "p1"}, nil)
	svc.providers["p1"] = client

	obs := newRecordingObserver()
	chunks, errs := svc.Stream(WithInferenceObserver(context.Background(), obs), &Request{
		Model:    "p1/m1",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if got, err := drain(t, chunks, errs); err != nil || got != "streamed" {
		t.Fatalf("stream = %q, %v", got, err)
	}

	if obs.counters["inference_attempts"] != 1 {
		t.Errorf("inference_attempts = %d, want 1", obs.counters["inference_attempts"])
	}
	var started, finished *observerEvent
	for i := range obs.events {
		switch obs.events[i].eventType {
		case "model_attempt_started":
			started = &obs.events[i]
		case "model_attempt_finished":
			finished = &obs.events[i]
		}
	}
	if started == nil || started.details["model"] != "m1" || started.details["provider"] != "p1" {
		t.Fatalf("model_attempt_started missing or wrong: %#v", started)
	}
	if body, _ := started.details["provider_request_json"].(string); body == "" {
		t.Errorf("the started event must carry the exact wire request; details = %#v", started.details)
	}
	// Recorded BEFORE the chunk channel closed: the caller reads the record as soon as it has drained
	// the stream (FinalizeStream stores the turn's diagnostics right after).
	if finished == nil || finished.status != "ok" {
		t.Fatalf("model_attempt_finished missing or not ok when the stream closed: %#v", finished)
	}
	if obs.summary["final_model"] != "m1" || obs.summary["final_provider"] != "p1" {
		t.Errorf("final_model/final_provider = %v/%v, want m1/p1", obs.summary["final_model"], obs.summary["final_provider"])
	}
}

func TestService_Stream_RecordsAFailedAttemptBeforeFallingBack(t *testing.T) {
	bad := sseServer(t, 500, `{"error":"boom"}`)
	good := sseServer(t, 200, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	c1, _ := NewClientWithHTTP(&Provider{Name: "p1", URL: bad.URL, Format: FormatOpenAI}, bad.Client())
	c2, _ := NewClientWithHTTP(&Provider{Name: "p2", URL: good.URL, Format: FormatOpenAI}, good.Client())
	svc, _ := NewService(ServiceConfig{Primary: "p1", Fallbacks: []string{"p2/m2"}}, nil)
	svc.providers["p1"], svc.providers["p2"] = c1, c2

	obs := newRecordingObserver()
	chunks, errs := svc.Stream(WithInferenceObserver(context.Background(), obs), &Request{
		Model:    "p1/m1",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if got, err := drain(t, chunks, errs); err != nil || got != "ok" {
		t.Fatalf("stream = %q, %v", got, err)
	}
	statuses := []string{}
	for _, e := range obs.events {
		if e.eventType == "model_attempt_finished" {
			statuses = append(statuses, e.status+":"+fmt.Sprint(e.details["provider"]))
		}
	}
	if obs.counters["inference_attempts"] != 2 || len(statuses) != 2 || statuses[0] != "error:p1" || statuses[1] != "ok:p2" {
		t.Fatalf("want two recorded attempts (p1 failed, p2 ok); attempts=%d finished=%v",
			obs.counters["inference_attempts"], statuses)
	}
	if obs.summary["final_provider"] != "p2" {
		t.Errorf("final_provider = %v, want p2", obs.summary["final_provider"])
	}
}
