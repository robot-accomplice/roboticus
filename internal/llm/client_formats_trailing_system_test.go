package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

// The context builder puts a system overlay AFTER the user turn. For a local model,
// consolidateSystemMessages merged it in front of the user turn unconditionally. On 2026-10-01 that
// was measured to cost the bundled 3B its literal output contracts: replaying the exact recorded
// request, the original order met the contract 7/10 and the consolidated order 0/10
// (docs/releases/v1.7.0-rca-web-chat-stream-liveness.md, section 8). Consolidation exists because
// strict templates (Mistral/Ministral) reject any system message but a leading one (e6ce8b89), so it
// must stay the default and be skipped only where the running template is PROVEN to accept the order.

func overlayRequest() *Request {
	return &Request{Model: "m", Messages: []Message{
		{Role: "system", Content: "leading"},
		{Role: "user", Content: "instruction"},
		{Role: "system", Content: "trailing overlay"},
	}}
}

func wireRoles(t *testing.T, c *Client, req *Request) []string {
	t.Helper()
	meta := c.normalizeProviderMessages(req)
	body, err := c.marshalOpenAICompatibleWithMessages(req, meta.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var payload struct {
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	roles := make([]string, 0, len(payload.Messages))
	for _, m := range payload.Messages {
		roles = append(roles, m.Role)
	}
	return roles
}

func localClient(t *testing.T, base string) *Client {
	t.Helper()
	t.Cleanup(func() { ForgetTrailingSystemSupport(base) })
	return &Client{provider: &Provider{URL: base, Format: FormatOpenAI, IsLocal: true}}
}

func TestMarshal_LocalUnprovenTemplateStillConsolidates(t *testing.T) {
	c := localClient(t, "http://127.0.0.1:1")
	if got := wireRoles(t, c, overlayRequest()); len(got) != 2 || got[0] != "system" || got[1] != "user" {
		t.Fatalf("an unprobed local template must keep the strict-template-safe shape; got %v", got)
	}
}

func TestMarshal_LocalTemplateProvenToAcceptTrailingSystemKeepsOrder(t *testing.T) {
	base := "http://127.0.0.1:2"
	c := localClient(t, base)
	RecordTrailingSystemSupport(base, true)
	got := wireRoles(t, c, overlayRequest())
	want := []string{"system", "user", "system"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("a template proven to accept a trailing system message must receive the overlay after the user turn; got %v", got)
	}
}

func TestMarshal_LocalTemplateProvenToRejectStillConsolidates(t *testing.T) {
	base := "http://127.0.0.1:3"
	c := localClient(t, base)
	RecordTrailingSystemSupport(base, false)
	if got := wireRoles(t, c, overlayRequest()); len(got) != 2 {
		t.Fatalf("a strict template must still get one leading system message; got %v", got)
	}
}

func TestMarshal_ProofIsPerProvider(t *testing.T) {
	RecordTrailingSystemSupport("http://127.0.0.1:4", true)
	t.Cleanup(func() { ForgetTrailingSystemSupport("http://127.0.0.1:4") })
	c := localClient(t, "http://127.0.0.1:5")
	if got := wireRoles(t, c, overlayRequest()); len(got) != 2 {
		t.Fatalf("one sidecar's proof must not change another provider's shape; got %v", got)
	}
}

// fakeSidecar answers /apply-template the way llama-server does for a lenient (Qwen) or a strict
// (Ministral) template, and records the messages it was asked to render.
func fakeSidecar(t *testing.T, status int, body string, seen *[]string) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apply-template" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, m := range req.Messages {
			*seen = append(*seen, m.Role)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return port
}

func TestProbeSidecarAcceptsTrailingSystem(t *testing.T) {
	var seen []string
	port := fakeSidecar(t, http.StatusOK, `{"prompt":"<|im_start|>system\nS1<|im_end|>..."}`, &seen)
	ok, err := ProbeSidecarAcceptsTrailingSystem(context.Background(), port)
	if err != nil || !ok {
		t.Fatalf("a template that renders the shape must report true; got %v, %v", ok, err)
	}
	if len(seen) != 3 || seen[0] != "system" || seen[1] != "user" || seen[2] != "system" {
		t.Fatalf("the probe must ask about the shape the context builder emits (system,user,system); sent %v", seen)
	}

	seen = nil
	port = fakeSidecar(t, http.StatusBadRequest, `{"error":{"code":400,"message":"Only user and assistant roles are supported!"}}`, &seen)
	ok, err = ProbeSidecarAcceptsTrailingSystem(context.Background(), port)
	if err != nil || ok {
		t.Fatalf("a strict template's 400 is a definite no, not an error; got %v, %v", ok, err)
	}
}

func TestProbeSidecarAcceptsTrailingSystem_UnknownIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler()) // an older llama-server without /apply-template
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	if ok, err := ProbeSidecarAcceptsTrailingSystem(context.Background(), port); err == nil || ok {
		t.Fatalf("a missing endpoint proves nothing about the template: want (false, error), got (%v, %v)", ok, err)
	}
	if ok, err := ProbeSidecarAcceptsTrailingSystem(context.Background(), 1); err == nil || ok {
		t.Fatalf("a transport failure must be (false, error), got (%v, %v)", ok, err)
	}
}
