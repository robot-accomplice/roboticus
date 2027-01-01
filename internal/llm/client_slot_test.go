package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestResolveLocalCacheSlot_IsolatesVoiceChatAndBackground(t *testing.T) {
	cases := []struct {
		name      string
		slots     int
		channel   string
		source    string
		caller    string
		wantSlot  int
		wantValid bool
	}{
		{"single slot omitted", 1, "listen", CostSourceInteractive, core.LLMCallerPipeline, 0, false},
		{"2 slots interactive", 2, "telegram", CostSourceInteractive, core.LLMCallerPipeline, 0, true},
		{"2 slots background", 2, "", CostSourceBackground, "memory_distillation", 1, true},
		{"4 slots listen dedicated", 4, "listen", CostSourceInteractive, core.LLMCallerPipeline, 0, true},
		{"4 slots telegram dedicated", 4, "telegram", CostSourceInteractive, core.LLMCallerPipeline, 1, true},
		{"4 slots agency isolated", 4, "agency", CostSourceAgency, core.LLMCallerPipeline, 3, true},
		{"4 slots background isolated", 4, "", CostSourceBackground, "session_nickname", 3, true},
		{"4 slots untagged background caller", 4, "", "", "memory_fact_extraction", 3, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slot, ok := resolveLocalCacheSlot(tc.slots, tc.channel, tc.source, tc.caller)
			if ok != tc.wantValid || slot != tc.wantSlot {
				t.Fatalf("resolveLocalCacheSlot(%d, %q, %q, %q) = (%d, %v), want (%d, %v)",
					tc.slots, tc.channel, tc.source, tc.caller, slot, ok, tc.wantSlot, tc.wantValid)
			}
		})
	}
}

type slotProbeDoer struct {
	calls int
	body  string
	code  int
}

func (d *slotProbeDoer) Do(req *http.Request) (*http.Response, error) {
	d.calls++
	return &http.Response{
		StatusCode: d.code,
		Body:       io.NopCloser(strings.NewReader(d.body)),
		Header:     make(http.Header),
	}, nil
}

func TestAssignLocalCacheSlot_ProbesOnceAndMarshalsIDSlot(t *testing.T) {
	const url = "http://slot-probe-test.local:8091"
	localSlotCountCache.Delete(url)
	defer localSlotCountCache.Delete(url)

	doer := &slotProbeDoer{code: http.StatusOK, body: `[{"id":0},{"id":1},{"id":2},{"id":3}]`}
	client, err := NewClientWithHTTP(&Provider{Name: "llama-cpp", URL: url, Format: FormatOpenAI, IsLocal: true}, doer)
	if err != nil {
		t.Fatal(err)
	}

	req := &Request{Model: "minicpm", Channel: "listen"}
	ctx := core.WithLLMCaller(WithCostSource(context.Background(), CostSourceInteractive, ""), core.LLMCallerPipeline)
	assignLocalCacheSlot(ctx, client, req)
	if req.CacheSlot == nil || *req.CacheSlot != 0 {
		t.Fatalf("listen CacheSlot = %v, want 0", req.CacheSlot)
	}

	bgReq := &Request{Model: "minicpm"}
	bgCtx := core.WithLLMCaller(WithCostSource(context.Background(), CostSourceBackground, "distill"), "memory_distillation")
	assignLocalCacheSlot(bgCtx, client, bgReq)
	if bgReq.CacheSlot == nil || *bgReq.CacheSlot != 3 {
		t.Fatalf("background CacheSlot = %v, want 3", bgReq.CacheSlot)
	}
	if doer.calls != 1 {
		t.Fatalf("expected /slots probe to be cached (1 call), got %d", doer.calls)
	}

	raw, err := client.marshalOpenAICompatibleWithMessages(bgReq, nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if got, ok := payload["id_slot"].(float64); !ok || int(got) != 3 {
		t.Fatalf("marshaled payload id_slot = %v, want 3", payload["id_slot"])
	}
}
