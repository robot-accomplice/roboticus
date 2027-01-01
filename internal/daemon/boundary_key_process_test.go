package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// KOP-396: the trust-boundary HMAC key is per DAEMON PROCESS (Jon, 2026-11-27). Every API
// call without a session id starts a new session, so a per-session key made the signed
// system message (message 0) differ at byte 26 between sessions. Sliding-window models on
// llama.cpp (gemma-4-12b on loyd) then re-read the whole prompt on every first call:
// cache_n=0, ~41.6 s prompt time. Two sessions with the same configuration must send a
// byte-identical system message, signed with the process key.
//
// Cost of the change: a leaked boundary signature now stays valid for the daemon
// process lifetime, not only to the end of the session. See newBoundarySecret.
func TestStreamAdapter_SignedSystemMessageIsIdenticalAcrossSessions(t *testing.T) {
	store := testutil.TempStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	}))
	defer srv.Close()
	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "test", URL: srv.URL, Format: llm.FormatOpenAI}},
		Primary:   "test/gpt-test",
	}, store)
	if err != nil {
		t.Fatalf("llm: %v", err)
	}
	defer llmSvc.Drain(5 * time.Second)

	processKey, err := newBoundarySecret()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	a := &streamAdapter{
		llmSvc:       llmSvc,
		promptConfig: agent.PromptConfig{AgentName: "Bot", BoundaryKey: processKey},
	}

	systemMessage := func(id string) string {
		sess := session.New(id, "a1", "Bot")
		sess.AddUserMessage("Hello")
		req, err := a.PrepareStream(context.Background(), sess)
		if err != nil {
			t.Fatalf("prepare %s: %v", id, err)
		}
		if len(req.Messages) == 0 {
			t.Fatalf("prepare %s: no messages", id)
		}
		return req.Messages[0].Content
	}

	first, second := systemMessage("session-one"), systemMessage("session-two")
	if first != second {
		t.Fatalf("system message differs between sessions (prefix cache miss on every first call):\n%q\n%q", first, second)
	}
	if _, ok := agent.VerifyHMACBoundary(first, processKey); !ok {
		t.Fatalf("system message is not signed with the process key: %q", first)
	}
}
