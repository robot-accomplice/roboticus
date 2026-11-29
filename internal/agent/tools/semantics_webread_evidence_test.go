package tools

import "testing"

// These predicates decide whether a web-read result may be delivered to a user as the answer when
// the model produced none. The question they answer is "is this evidence about what was asked",
// which is NOT the question IsPermanentWebFailure answers ("is retrying this source futile").
// Keeping the two apart is deliberate: a 503 is retryable and is still not evidence.
//
// Shapes below are taken from recorded soak state (KOP-186) and from web.go's own format string.

func TestWebReadOutputFailedAtSource(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"recorded 404, doubled status as web.go writes it",
			"Source URL: https://weatherapi.com/gweb/rest/v1/current.json\nHTTP 404 404 Not Found\n\nNot Found", true},
		{"recorded 401 with a JSON error body",
			"Source URL: https://api.openweathermap.org/data/2.5/weather\nHTTP 401 401 Unauthorized\n\n{\"cod\":401}", true},
		{"a 503 is transient for retry purposes and still not evidence",
			"Source URL: https://example.com\nHTTP 503 503 Service Unavailable\n\nupstream down", true},
		{"a 429 likewise",
			"Source URL: https://example.com\nHTTP 429 429 Too Many Requests\n\nslow down", true},
		{"a 200 with content is evidence",
			"Source URL: https://wttr.in/Meyrin\nHTTP 200 200 OK\n\nMeyrin: 7 degrees, partly cloudy.", false},
		{"a raw status line, the other grammar",
			"URL: https://example.com\nHTTP/1.1 403 Forbidden\n\ndenied", true},
		{"no grounding at all is not this grammar and must not be judged by it",
			"port = 18789\nbind = \"localhost\"", false},
		{"a status code inside the BODY must not condemn a successful fetch",
			"Source URL: https://example.com\nHTTP 200 200 OK\n\nThe service returns HTTP 500 when the quota is exhausted.", false},
	}
	for _, tc := range cases {
		if got := WebReadOutputFailedAtSource(tc.output); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWebReadResponseBody(t *testing.T) {
	body, ok := WebReadResponseBody(
		"Source URL: https://wttr.in/Meyrin\nHTTP 200 200 OK\n\nMeyrin: 7 degrees, partly cloudy.")
	if !ok || body != "Meyrin: 7 degrees, partly cloudy." {
		t.Errorf("body split: got %q, ok=%v", body, ok)
	}

	// The whole point: the grounding is readable prose, so the body must be judged on its own.
	body, ok = WebReadResponseBody(
		"Source URL: https://news.google.com/home\nHTTP 200 200 OK\n\n<!doctype html><html lang=\"en\">")
	if !ok {
		t.Fatal("a grounded result was not recognised as one")
	}
	if !ToolOutputIsSerializedPayload(body) {
		t.Errorf("a raw document behind a grounding header must read as a serialized payload: %q", body)
	}

	// Grounding and nothing else is the literal ticket title: URL/status-only output accepted as
	// source evidence. An empty body must be recognisable as such.
	body, ok = WebReadResponseBody("Source URL: https://example.com\nHTTP 200 200 OK\n")
	if !ok || body != "" {
		t.Errorf("status-only result: got body %q, ok=%v", body, ok)
	}
	if !ToolOutputLacksReadableContent(body) {
		t.Error("an empty body must not pass the readability filter")
	}

	// A tool result that is not in this grammar must be handed back whole, not silently emptied.
	if _, ok := WebReadResponseBody("Example Domain -- the page title observed at https://example.com"); ok {
		t.Error("ungrounded output must not be treated as a web-read result")
	}
}

func TestToolOutputIsSerializedPayload_RecognisesMarkup(t *testing.T) {
	for _, s := range []string{"{\"tabs\":[]}", "[1,2,3]", "<!doctype html>", "<html>", "  <?xml version=\"1.0\"?>"} {
		if !ToolOutputIsSerializedPayload(s) {
			t.Errorf("%q must read as a serialized payload", s)
		}
	}
	for _, s := range []string{"", "Meyrin: 7 degrees.", "The config uses { } for blocks."} {
		if ToolOutputIsSerializedPayload(s) {
			t.Errorf("%q is prose and must not be rejected", s)
		}
	}
}

func TestWebReadFailureFromOutput(t *testing.T) {
	// The host, not the full URL: these endpoints are often model-invented and carry a literal
	// placeholder key, and repeating one in a user-facing sentence reads as a citation.
	f, ok := WebReadFailureFromOutput(
		"Source URL: https://api.openweathermap.org/data/2.5/weather?q=Mayran&appid=YOUR_API_KEY\n" +
			"HTTP 401 401 Unauthorized\n\n{\"cod\":401}")
	if !ok || f.Host != "api.openweathermap.org" || f.Status != "401" {
		t.Fatalf("got %+v, ok=%v", f, ok)
	}

	// A successful read is not a failure, whatever its body looks like. The caller builds "I could
	// not retrieve" from this, and that sentence is false the moment a source answered.
	if _, ok := WebReadFailureFromOutput(
		"Source URL: https://wttr.in/Meyrin\nHTTP 200 200 OK\n\nMeyrin: 7 degrees."); ok {
		t.Error("a 200 must not be reported as a source failure")
	}

	// Output that is not in the web-read grammar carries no such fact to report.
	if _, ok := WebReadFailureFromOutput("Error: file not found"); ok {
		t.Error("non-web output must not be reported as a web source failure")
	}
}
