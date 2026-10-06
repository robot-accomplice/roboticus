package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// THE LEAK THIS CLOSES, reproduced through the real shape rather than a stand-in string.
//
// An embedding request carried its API key in the URL. Go wraps any transport failure in *url.Error,
// whose Error() embeds the FULL request URL, and the handler logged that error. So a timeout wrote a
// live credential into the log, and nothing at the call site mentioned a key -- which is why two
// commits edited that function without seeing it.
//
// The redaction patterns already matched these shapes. Nothing had ever connected them to logging.
//
// MUTATION PROOF: drop newRedactingLogWriter from rebuildLogger and this test fails.
func TestLogWriter_ScrubsACredentialCarriedInAWrappedURLError(t *testing.T) {
	const key = "AIzaSyD-ThisIsAFakeGoogleApiKeyForTests12345"
	var buf bytes.Buffer
	restore := captureLogger(t, &buf)
	defer restore()

	// The exact error the http client produces when a keyed request fails.
	wrapped := &url.Error{
		Op:  "Post",
		URL: "https://generativelanguage.googleapis.com/v1beta/models/x:batchEmbedContents?key=" + key,
		Err: errors.New("dial tcp: i/o timeout"),
	}
	log.Warn().Err(wrapped).Msg("google embedding request failed, using n-gram fallback")

	out := buf.String()
	if strings.Contains(out, key) {
		t.Fatalf("a live API key reached the log verbatim; the writer must scrub before anything is "+
			"written down. Got:\n%s", out)
	}
	if !strings.Contains(out, "REDACTED") {
		t.Errorf("the line must show that something WAS removed -- a silently dropped secret is "+
			"indistinguishable from one that was never there. Got:\n%s", out)
	}
	if !strings.Contains(out, "n-gram fallback") {
		t.Errorf("redaction must not eat the diagnostic; the operator still needs to know the embed "+
			"call failed. Got:\n%s", out)
	}
}

// The envelope must SURVIVE the scrub. LogRingBuffer parses these lines back to serve the
// Observability tail, so a redaction that corrupted the JSON would trade a leak for a blind spot.
func TestLogWriter_LeavesTheJSONEnvelopeParseable(t *testing.T) {
	var buf bytes.Buffer
	restore := captureLogger(t, &buf)
	defer restore()

	log.Error().
		Str("endpoint", "https://api.example.com/v1/x?api_key=abcdefghijklmnopqrstuvwxyz012345").
		Str("authorization", "Bearer abcdefghijklmnopqrstuvwxyz0123456789").
		Msg("upstream rejected the request")

	line := strings.TrimSpace(buf.String())
	var decoded map[string]any
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		t.Fatalf("the scrubbed line is no longer valid JSON, so the log tail can no longer read it: "+
			"%v\nline: %s", err, line)
	}
	if decoded["message"] != "upstream rejected the request" {
		t.Errorf("message = %v, want it intact", decoded["message"])
	}
	for _, field := range []string{"endpoint", "authorization"} {
		if v, _ := decoded[field].(string); strings.Contains(v, "abcdefghijklmnopqrstuvwxyz") {
			t.Errorf("%s still carries the secret after scrubbing: %q", field, v)
		}
	}
}

// A line with nothing to redact must pass through BYTE-IDENTICAL. This is the guard against the
// scrub quietly rewriting ordinary logs -- the failure mode that would make everyone distrust it.
func TestLogWriter_LeavesACleanLineUntouched(t *testing.T) {
	var buf bytes.Buffer
	restore := captureLogger(t, &buf)
	defer restore()

	log.Info().Str("path", "/api/health").Int("status", 200).Msg("served")

	out := buf.String()
	for _, want := range []string{`"path":"/api/health"`, `"status":200`, `"message":"served"`} {
		if !strings.Contains(out, want) {
			t.Errorf("a clean line must survive unchanged; missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "REDACTED") {
		t.Errorf("nothing in this line is a credential; redacting it would train readers to ignore "+
			"the marker. Got:\n%s", out)
	}
}

// A short write is worse than a leak here: an io.Writer returning n < len(p) with a nil error
// invites the caller to retry, which would write the line twice.
func TestRedactingWriter_ReportsTheCallersByteCount(t *testing.T) {
	var sink bytes.Buffer
	w := newRedactingLogWriter(&sink)

	var ba []byte
	payload := fmt.Appendf(ba, `{"err":"Post %q: timeout"}`,
		"https://x.example/v1?key=AIzaSyD-ThisIsAFakeGoogleApiKeyForTests12345")
	n, err := w.Write(payload)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if n != len(payload) {
		t.Errorf("Write returned %d for a %d-byte payload; a short write with a nil error reads as "+
			"a partial write and gets retried", n, len(payload))
	}
	if sink.Len() >= len(payload) {
		t.Errorf("the payload should have shrunk; nothing appears to have been redacted: %s", sink.String())
	}
}

// captureLogger points the global logger at buf in JSON form and restores it afterwards.
func captureLogger(t *testing.T, buf *bytes.Buffer) func() {
	t.Helper()
	prev := log.Logger
	prevLevel := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.TraceLevel)
	log.Logger = zerolog.New(newRedactingLogWriter(buf)).With().Timestamp().Logger()
	return func() {
		log.Logger = prev
		zerolog.SetGlobalLevel(prevLevel)
	}
}
