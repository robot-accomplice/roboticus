package llm_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/llm"
)

// TestOutboundRequest_NeverCarriesResumeToolCallID pins a property of the async-approval resume
// path (KOP-376).
//
// A resumed gated call carries the id agent.ResumeToolCallIDPrefix+<approval id>. The prefix is an
// internal marker: resolveAsyncApprovalID reads the approval id back from it. It must never reach
// a provider. The approval id holds the session id, so the raw value would send an internal key
// to a third party. It is also not 9 alphanumerics, and a Mistral chat template refuses the whole
// request on such an id (the v1.7.0 Gate 3 failure).
//
// conformToolCallIDs rewrites every id at the one boundary each request passes. This test sends a
// real request for every wire format and reads the bytes the server receives. It does not call the
// normalizer directly, so a later serializer that bypasses the boundary also fails it.
func TestOutboundRequest_NeverCarriesResumeToolCallID(t *testing.T) {
	const approvalID = "sess-1:0123456789abcdef0123456789abcdef"
	resumeID := agent.ResumeToolCallIDPrefix + approvalID

	for _, format := range llm.ValidAPIFormats() {
		t.Run(string(format), func(t *testing.T) {
			var (
				mu   sync.Mutex
				body []byte
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				body = b
				mu.Unlock()
				// The response does not matter. The test reads only the request.
				http.Error(w, "test server", http.StatusTeapot)
			}))
			t.Cleanup(srv.Close)

			c, err := llm.NewClient(&llm.Provider{Name: "id-probe", URL: srv.URL, Format: format, IsLocal: true})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			req := &llm.Request{
				Model: "m",
				// A tool roster keeps the structured tool history, so the ids are on the wire and
				// this test can see them.
				Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "send_email"}}},
				Messages: []llm.Message{
					{Role: "user", Content: "send the report"},
					{Role: "assistant", ToolCalls: []llm.ToolCall{{
						ID: resumeID, Type: "function",
						Function: llm.ToolCallFunc{Name: "send_email", Arguments: `{"to":"ops@example.com"}`},
					}}},
					{Role: "tool", ToolCallID: resumeID, Name: "send_email", Content: "sent"},
				},
			}
			_, _ = c.Complete(context.Background(), req)

			mu.Lock()
			defer mu.Unlock()
			// Prove the check can find something: the request reached the server and carried the
			// tool call. Without this, a format that sent nothing would pass.
			if !strings.Contains(string(body), "send_email") {
				t.Fatalf("the request did not carry the tool call, so the id check proves nothing: %s", body)
			}
			if strings.Contains(string(body), agent.ResumeToolCallIDPrefix) {
				t.Errorf("outbound %s request carries the internal resume id prefix: %s", format, body)
			}
			if strings.Contains(string(body), approvalID) {
				t.Errorf("outbound %s request carries the approval id: %s", format, body)
			}
		})
	}
}
