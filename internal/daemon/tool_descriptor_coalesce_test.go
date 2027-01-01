package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/llm"
)

func TestGoEmbedToolDescriptors_CoalescesOverlappingPasses(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var inFlight, maxConc, calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxConc.Load()
			if cur <= prev || maxConc.CompareAndSwap(prev, cur) {
				break
			}
		}
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		var body struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		out := struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}{}
		for range body.Input {
			out.Data = append(out.Data, struct {
				Embedding []float32 `json:"embedding"`
			}{Embedding: []float32{1, 0, 0}})
		}
		inFlight.Add(-1)
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "test-embed",
		URL:            srv.URL,
		EmbeddingModel: "test-model",
		EmbeddingPath:  "/v1/embeddings",
		Format:         llm.FormatOpenAI,
		IsLocal:        true,
	})
	d := &Daemon{
		appState:    &api.AppState{Tools: reg},
		embedClient: ec,
	}

	ctx := context.Background()
	d.goEmbedToolDescriptors(ctx)
	<-started

	// Fire 4 overlapping re-embed requests while the first pass is still in flight.
	for i := 0; i < 4; i++ {
		d.goEmbedToolDescriptors(ctx)
	}
	close(release)
	d.wg.Wait()

	if got := maxConc.Load(); got != 1 {
		t.Fatalf("max concurrent embed passes = %d, want 1 (must never overlap)", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("total embed passes = %d, want 2 (in-flight pass + 1 coalesced follow-up)", got)
	}
}
