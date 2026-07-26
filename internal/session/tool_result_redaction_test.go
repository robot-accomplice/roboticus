package session

import (
	"strings"
	"testing"

	"roboticus/internal/redact"
)

const probeAPIKey = "sk-livetestkey0123456789abcdefghij"

// The defect this closes, stated as the test: tool INPUT was scrubbed at persistence and the
// DISCARDED overflow tail was scrubbed at parking, while the KEPT head of the output -- the part the
// model actually reads and the transcript actually stores -- went through untouched for every
// non-browser tool. http_fetch, file, mail and the MCP bridge all reach context this way.
//
// It is asserted at the sink with an arbitrary tool name on purpose. Naming a tool would reproduce
// the exact mistake being fixed: a per-tool assertion passes while the sibling tools leak.
func TestAddToolResult_ScrubsCredentialsForAnyTool(t *testing.T) {
	for _, tool := range []string{"http_fetch", "file_read", "mail_read", "some_future_mcp_tool"} {
		s := &Session{}
		s.AddToolResult("call-1", tool, `{"authorization":"`+probeAPIKey+`"}`, false)

		msgs := s.Messages()
		last := msgs[len(msgs)-1]
		if strings.Contains(last.Content, probeAPIKey) {
			t.Errorf("%s: credential reached model context and the transcript: %q", tool, last.Content)
		}
		if !strings.Contains(last.Content, "authorization") {
			t.Errorf("%s: scrub destroyed the surrounding output: %q", tool, last.Content)
		}
	}
}

// The metadata form has its OWN caller (Loop.recordToolSuccess) that never touches AddToolResult, so
// a scrub placed on the wrapper alone would have left the primary success path unprotected while
// looking complete. This is the same class of defect as the one above, one level down.
func TestAddToolResultWithMetadata_IsScrubbedToo(t *testing.T) {
	s := &Session{}
	s.AddToolResultWithMetadata("call-1", "http_fetch", "token: "+probeAPIKey, nil, false)

	msgs := s.Messages()
	if strings.Contains(msgs[len(msgs)-1].Content, probeAPIKey) {
		t.Errorf("credential reached context via the metadata form: %q", msgs[len(msgs)-1].Content)
	}
}

// An error result is still tool output and can still carry a credential -- a failing HTTP call
// commonly echoes the request headers back in its error body.
func TestAddToolResult_ErrorResultsAreScrubbedAsWell(t *testing.T) {
	s := &Session{}
	s.AddToolResult("call-1", "http_fetch", "401 unauthorized for token "+probeAPIKey, true)

	msgs := s.Messages()
	content := msgs[len(msgs)-1].Content
	if strings.Contains(content, probeAPIKey) {
		t.Errorf("credential survived in an error result: %q", content)
	}
	if !strings.HasPrefix(content, "Error: ") {
		t.Errorf("the error framing must survive the scrub: %q", content)
	}
}

// Tool results must NOT have operator identity scrubbed. Reading the operator's own document, or
// their own calendar, has to come back intact or the agent cannot work with it. This is why the sink
// calls redact.Credentials and not redact.RedactSecrets; identity scrubbing belongs on the
// untrusted-remote input path (the browser tools), not on everything that enters context.
func TestAddToolResult_DoesNotScrubOperatorIdentity(t *testing.T) {
	redact.RegisterIdentityValues([]string{"Springfield"})
	t.Cleanup(func() { redact.RegisterIdentityValues(nil) })

	s := &Session{}
	s.AddToolResult("call-1", "file_read", "Address on file: Springfield", false)

	msgs := s.Messages()
	if !strings.Contains(msgs[len(msgs)-1].Content, "Springfield") {
		t.Errorf("the operator's own document came back redacted: %q", msgs[len(msgs)-1].Content)
	}
}
