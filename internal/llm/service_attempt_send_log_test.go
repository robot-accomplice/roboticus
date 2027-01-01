package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The agent loop logs its send line before routing, when the request names no model, so that
// line cannot say where the call goes. Live, 2026-12-05: a Telegram turn routed to
// strata/qwen3.8-flash-next-q2_0 logged "llm=unknown model=" and nothing at INFO named the route
// until the call ended. The service picks the route, so each attempt it sends must name it, with
// the caller, BEFORE the provider answers: a call that hangs must still be attributable.
func TestService_Complete_LogsTheRoutedModelBeforeTheCallReturns(t *testing.T) {
	var out string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer ts.Close()
	client, _ := NewClientWithHTTP(&Provider{Name: "strata", URL: ts.URL, Format: FormatOpenAI}, ts.Client())
	svc, _ := NewService(ServiceConfig{Primary: "strata/qwen-q2"}, nil)
	svc.providers["strata"] = client

	out = captureDiagLog(t, func() {
		ctx := core.WithLLMCaller(context.Background(), "pipeline")
		// No Model: the router resolves it, as on a live turn.
		if _, err := svc.Complete(ctx, &Request{Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
			t.Fatalf("Complete: %v", err)
		}
	})
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "llm attempt: sending request") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no per-attempt send line: a hanging call would show no route at INFO. log:\n%s", out)
	}
	for _, want := range []string{`"llm":"strata/qwen-q2"`, `"llm_caller":"pipeline"`} {
		if !strings.Contains(line, want) {
			t.Errorf("send line lacks %s: %s", want, line)
		}
	}
}
