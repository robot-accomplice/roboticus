package pipeline

import (
	"strings"
	"testing"
)

// recoverEmptyFinalResponse replaces a blank final response with observed tool output. When the
// observation is a refused web request, that substitution hands the user the engine's own fetch
// transcript and calls it an answer. KOP-186 measured this failure on the agent loop's twin of
// this function; the grammar and the join are identical here, so the same bytes are used.
const recordedRefusedFetch = "Source URL: https://api.openweathermap.org/data/2.5/weather?q=Mayran" +
	"&appid=YOUR_API_KEY&units=metric\nHTTP 401 401 Unauthorized\n\n" +
	`{"cod":401, "message": "Invalid API key. Please see https://openweathermap.org/faq#error401 for more info."}`

func TestSynthesizePipelineResultFromToolObservations_RefusedFetchIsNotAnAnswer(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch", recordedRefusedFetch, false)

	if got := synthesizePipelineResultFromToolObservations(session); got != "" {
		t.Fatalf("a refused web request must not become the user's answer: %q", got)
	}
}

func TestSynthesizePipelineResultFromToolObservations_RawDocumentIsNotAnAnswer(t *testing.T) {
	// HTTP 200, so the status check cannot reach it. The body is a machine serialization.
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch",
		"Source URL: https://news.google.com/home\nHTTP 200 200 OK\n\n"+
			`<!doctype html><html lang="en-US"><head><base href="https://news.google.com/">`, false)

	if got := synthesizePipelineResultFromToolObservations(session); got != "" {
		t.Fatalf("a raw document must not become the user's answer: %q", got)
	}
}

func TestSynthesizePipelineResultFromToolObservations_GroundedPageStillSynthesizes(t *testing.T) {
	// The control. The fix must not become "stop synthesizing from web evidence": a page that
	// answered the question still reaches the user, and keeps its provenance.
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch",
		"Source URL: https://wttr.in/Meyrin\nHTTP 200 200 OK\n\nMeyrin: 7 degrees, partly cloudy.", false)

	got := synthesizePipelineResultFromToolObservations(session)
	if !strings.Contains(got, "7 degrees") {
		t.Fatalf("real retrieved content must still reach the user: %q", got)
	}
	if !strings.Contains(got, "wttr.in") {
		t.Fatalf("surviving evidence must keep its provenance: %q", got)
	}
}
