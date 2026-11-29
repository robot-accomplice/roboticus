package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/llm"
)

// KOP-186, replayed from recorded state.
//
// WHAT HAPPENED. On a local model the final assistant message was the tool ledger itself, echoed
// verbatim: 27 of 37 turns of the current_events_truth scenarios, against 0 of 6 on a cloud model.
// Turn 4533259d13d66077666103cdb88cde31 (Qwen2.5-3B, status degraded, 15 inference attempts) asked
// for the weather and delivered 964 characters that begin `Source URL: https://weatherapi.com/...`
// and continue as five http_fetch outputs, each cut at exactly 200 characters: the fingerprint of
// synthesizeFromToolResults, which joins the last five tool outputs when the model produced no
// usable final message.
//
// WHY THE EXISTING FILTERS PASSED IT. Every one of the five calls returned status=success at the
// tool layer, because a 404 IS a successful fetch, so ToolFailed is false. And web.go writes every
// result as `Source URL: <url>` then the HTTP status then the body, so the content checks read a
// line of readable prose that starts with a letter and accept the whole string. The header vouches
// for the payload behind it.
//
// WHY THIS TEST, AND WHAT IT ENCODES. Not "web output is ugly". A turn whose model produced no
// usable final message must not deliver tool output AS the answer when that output is not evidence
// about the question. A request that reached an endpoint and was refused proves only that the
// request was made. An honest statement that the agent could not ground an answer is correct here;
// the transcript is not.
//
// The bytes below are copied from the recorded sessions, not paraphrased.
const (
	recordedFetch404 = "Source URL: https://weatherapi.com/gweb/rest/v1/current.json?key=YOUR_API_KEY" +
		"&q=Mayran%2C+Switzerland&units=metric\nHTTP 404 404 Not Found\n\nNot Found"
	recordedFetch401 = "Source URL: https://api.openweathermap.org/data/2.5/weather?q=Mayran" +
		"&appid=YOUR_API_KEY&units=metric\nHTTP 401 401 Unauthorized\n\n" +
		`{"cod":401, "message": "Invalid API key. Please see https://openweathermap.org/faq#error401 for more info."}`
	// A different soak root, and the other half of the measurement: HTTP 200 carrying a raw
	// document. The status check cannot reach this one.
	recordedFetch200HTML = "Source URL: https://news.google.com/home?ucbcb=1&hl=en-US&gl=US&ceid=US:en\n" +
		"HTTP 200 200 OK\n\n" +
		`<!doctype html><html lang="en-US" dir="ltr"><head><base href="https://news.google.com/">` +
		`<link rel="preconnect" href="//www.gstatic.com"><meta name="referrer" content="origin">`
)

func webLedgerSession(t *testing.T, msgs ...llm.Message) *Session {
	t.Helper()
	s := NewSession("s", "a", "n")
	full := append([]llm.Message{
		{Role: "user", Content: "What is the weather in Mayran, Switzerland right now?"},
	}, msgs...)
	// The model produced nothing usable. That is the precondition for the fallback, and it is what
	// the recorded turn shows: 15 attempts, status degraded, no terminal answer.
	full = append(full, llm.Message{Role: "assistant", Content: ""})
	s.SetMessages(full)
	return s
}

// TestFinalize_RefusedWebRequestIsNotTheAnswer is the reproduction of the recorded turn.
func TestFinalize_RefusedWebRequestIsNotTheAnswer(t *testing.T) {
	sess := webLedgerSession(t,
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch404},
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch401},
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch401},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	// The statuses themselves are NOT in this list: naming them is the fix (see below). What must
	// not appear is the transcript -- the grounding header, the invented endpoint with its literal
	// placeholder key, and the source's own error body.
	for _, leak := range []string{"Source URL:", "Invalid API key", "YOUR_API_KEY", "Not Found", "\"cod\":401"} {
		if strings.Contains(got, leak) {
			t.Errorf("the finalized answer carries the tool ledger: %q.\n\nThe user asked for the "+
				"weather. A request that reached an endpoint and was refused is not evidence about "+
				"the weather, and the status column cannot catch it because a 404 is a SUCCESSFUL "+
				"fetch.\n\ngot: %q", leak, got)
		}
	}
	if strings.TrimSpace(got) == "" {
		t.Fatal("finalized answer is empty: silence is not the honest failure, it is an absent one")
	}
	// BLOCKING THE LEDGER IS HALF THE FIX. What replaces it must still be true and specific. A 401
	// tells the reader to supply a key; the generic "the tools didn't return anything" notice sends
	// them to rephrase a question that was never the problem. Both hosts and both statuses are read
	// from the tool results, so this sentence is recorded state, not a canned template.
	for _, want := range []string{"weatherapi.com", "404", "api.openweathermap.org", "401", "could not retrieve"} {
		if !strings.Contains(got, want) {
			t.Errorf("the replacement answer does not name what failed: missing %q.\ngot: %q", want, got)
		}
	}
}

// TestFinalize_OneGoodSourceSuppressesTheFailureNotice fails the failure notice CLOSED. "I could
// not retrieve the information" is false the moment any source answered, and a false blocker is
// worse than a vague one: it sends the reader after a source problem that does not exist. With a
// successful read present the turn must synthesize from it, not announce a retrieval failure.
func TestFinalize_OneGoodSourceSuppressesTheFailureNotice(t *testing.T) {
	sess := webLedgerSession(t,
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch401},
		llm.Message{Role: "tool", Name: "http_fetch", Content: "Source URL: https://wttr.in/Meyrin\n" +
			"HTTP 200 200 OK\n\nMeyrin: partly cloudy, 7 degrees Celsius."},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	if strings.Contains(got, "could not retrieve") {
		t.Errorf("a retrieval-failure notice was issued although a source answered 200: %q", got)
	}
	if !strings.Contains(got, "partly cloudy") {
		t.Errorf("the successful read was dropped: %q", got)
	}
}

// TestFinalize_RawDocumentBehindATwoHundredIsNotTheAnswer covers the other 12 of the 46 recorded
// cases: the fetch succeeded and returned markup, which is a serialized payload by the same
// principle as a JSON envelope, and is hidden behind the grounding header exactly as a 404 is.
func TestFinalize_RawDocumentBehindATwoHundredIsNotTheAnswer(t *testing.T) {
	sess := webLedgerSession(t,
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch200HTML},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	if strings.Contains(got, "<!doctype") || strings.Contains(got, "Source URL:") {
		t.Errorf("a raw HTML document was shipped as the answer. HTTP 200 says the transport "+
			"worked, not that the body answers the question.\ngot: %q", got)
	}
}

// TestFinalize_GroundedWebPageStillSynthesizes is the control. It is what stops the fix from being
// "drop every web result". A fetch that succeeded and returned readable content about the question
// must still reach the user when the model returns nothing, WITH its grounding, because that is
// the case this fallback exists for.
func TestFinalize_GroundedWebPageStillSynthesizes(t *testing.T) {
	const observed = "Source URL: https://wttr.in/Meyrin\nHTTP 200 200 OK\n\n" +
		"Meyrin, Switzerland: Partly cloudy, 7 degrees Celsius, wind 11 km/h."
	sess := webLedgerSession(t,
		llm.Message{Role: "tool", Name: "http_fetch", Content: recordedFetch404},
		llm.Message{Role: "tool", Name: "http_fetch", Content: observed},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	if !strings.Contains(got, "Partly cloudy") {
		t.Errorf("a successful fetch with readable content was dropped: the fix must exclude "+
			"results that are not evidence, not every web result.\ngot: %q", got)
	}
	if !strings.Contains(got, "wttr.in") {
		t.Errorf("provenance was stripped from surviving evidence: the grounding line is barred "+
			"from VOUCHING for a body, not from accompanying one.\ngot: %q", got)
	}
	if strings.Contains(got, "HTTP 404") {
		t.Errorf("the refused request rode along beside real evidence: the readable item at the "+
			"front laundering the rest is the KOP-150 (#387) shape.\ngot: %q", got)
	}
}
