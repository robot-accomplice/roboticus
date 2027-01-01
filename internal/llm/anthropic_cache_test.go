package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func TestAnthropicPromptCaching_SystemAndThreeBreakpoints(t *testing.T) {
	c, err := NewClient(&Provider{
		Name:           "anthropic",
		Format:         FormatAnthropic,
		PromptCacheTTL: "1h",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	req := &Request{
		Model: "claude-sonnet-4-5",
		Messages: []Message{
			{Role: "system", Content: "Stable system identity and rules."},
			{Role: "system", Content: "Volatile dynamic grounding for this turn."},
			{Role: "user", Content: "Turn 1 question"},
			{Role: "assistant", Content: "Turn 1 answer"},
			{Role: "user", Content: "Turn 2 question"},
			{Role: "assistant", Content: "Turn 2 answer"},
			{Role: "user", Content: "Turn 3 question"},
		},
	}

	raw, err := c.marshalAnthropic(req)
	if err != nil {
		t.Fatalf("marshalAnthropic: %v", err)
	}

	var body struct {
		System []struct {
			Type         string         `json:"type"`
			Text         string         `json:"text"`
			CacheControl map[string]any `json:"cache_control,omitempty"`
		} `json:"system"`
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}

	if len(body.System) != 2 {
		t.Fatalf("expected 2 system content blocks, got %d", len(body.System))
	}
	if body.System[0].CacheControl == nil || body.System[0].CacheControl["ttl"] != "1h" {
		t.Fatalf("expected cache_control with ttl=1h on stable system block 0, got %+v", body.System[0].CacheControl)
	}
	if body.System[1].CacheControl != nil {
		t.Fatalf("volatile system block 1 must not carry cache_control, got %+v", body.System[1].CacheControl)
	}

	// Verify exactly 3 trailing non-system messages carry cache_control (total 4 breakpoints).
	msgBreakpoints := 0
	for i, m := range body.Messages {
		blocks, isArr := m.Content.([]any)
		if i < len(body.Messages)-3 {
			if isArr {
				t.Fatalf("message %d should not carry cache_control block", i)
			}
			continue
		}
		if !isArr || len(blocks) != 1 {
			t.Fatalf("trailing message %d expected 1 content block with cache_control, got %#v", i, m.Content)
		}
		blk := blocks[0].(map[string]any)
		if blk["cache_control"] == nil {
			t.Fatalf("trailing message %d missing cache_control", i)
		}
		msgBreakpoints++
	}
	if msgBreakpoints != 3 {
		t.Fatalf("expected 3 message breakpoints (4 total with system), got %d", msgBreakpoints)
	}
}

func TestAnthropicPromptCaching_VolatileChangeDoesNotMoveStableBreakpoint(t *testing.T) {
	c, err := NewClient(&Provider{Name: "anthropic", Format: FormatAnthropic, PromptCacheTTL: "5m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	makeReq := func(volatile string) *Request {
		return &Request{
			Model: "claude-sonnet-4-5",
			Messages: []Message{
				{Role: "system", Content: "Immutable stable system prefix."},
				{Role: "system", Content: volatile},
				{Role: "user", Content: "Hello"},
			},
		}
	}

	rawA, err := c.marshalAnthropic(makeReq("Dynamic memory A"))
	if err != nil {
		t.Fatalf("marshal A: %v", err)
	}
	rawB, err := c.marshalAnthropic(makeReq("Completely different dynamic memory B with extra tokens"))
	if err != nil {
		t.Fatalf("marshal B: %v", err)
	}

	var pA, pB struct {
		System []map[string]any `json:"system"`
	}
	_ = json.Unmarshal(rawA, &pA)
	_ = json.Unmarshal(rawB, &pB)

	bA, _ := json.Marshal(pA.System[0])
	bB, _ := json.Marshal(pB.System[0])
	if string(bA) != string(bB) {
		t.Fatalf("volatile system change altered stable system breakpoint block:\nA: %s\nB: %s", bA, bB)
	}
}

func TestAnthropicPromptCaching_DisabledEmitsNoCacheControl(t *testing.T) {
	off := false
	c, err := NewClient(&Provider{
		Name:          "anthropic",
		Format:        FormatAnthropic,
		PromptCaching: &off,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	raw, err := c.marshalAnthropic(&Request{
		Model: "claude-sonnet-4-5",
		Messages: []Message{
			{Role: "system", Content: "System"},
			{Role: "user", Content: "Hello"},
		},
	})
	if err != nil {
		t.Fatalf("marshalAnthropic: %v", err)
	}
	if strings.Contains(string(raw), "cache_control") {
		t.Fatalf("disabled prompt caching must emit zero cache_control keys, got: %s", string(raw))
	}
}

func TestAnthropicPromptCaching_TwoTurnSessionPersistsCacheTokens(t *testing.T) {
	turn := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		usage := map[string]int{
			"input_tokens":                120,
			"output_tokens":               40,
			"cache_creation_input_tokens": 1500,
			"cache_read_input_tokens":     0,
		}
		if turn >= 2 {
			usage["cache_creation_input_tokens"] = 0
			usage["cache_read_input_tokens"] = 1500
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_" + string(rune('0'+turn)),
			"model":       "claude-sonnet-4-5",
			"stop_reason": "end_turn",
			"content":     []map[string]any{{"type": "text", "text": "ok"}},
			"usage":       usage,
		})
	}))
	defer srv.Close()

	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	prov := &Provider{
		Name:             "anthropic",
		URL:              srv.URL,
		ChatPath:         "/v1/messages",
		Format:           FormatAnthropic,
		CostPerInputTok:  0.000003,
		CostPerOutputTok: 0.000015,
	}
	client, err := NewClientWithHTTP(prov, srv.Client())
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}
	svc := &Service{
		providers: map[string]*Client{"anthropic": client},
		store:     store,
	}

	req := &Request{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{{Role: "system", Content: "Stable"}, {Role: "user", Content: "Hi"}},
	}
	resp1, err := client.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("turn 1 Complete: %v", err)
	}
	svc.recordCostWithMeta(context.Background(), "anthropic", resp1, CostMetadata{TurnID: "t1"})

	resp2, err := client.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("turn 2 Complete: %v", err)
	}
	if resp2.Usage.CacheReadTokens != 1500 {
		t.Fatalf("turn 2 CacheReadTokens = %d, want 1500", resp2.Usage.CacheReadTokens)
	}
	svc.recordCostWithMeta(context.Background(), "anthropic", resp2, CostMetadata{TurnID: "t2"})

	var created, read int
	if err := store.QueryRowContext(context.Background(),
		`SELECT SUM(cache_creation_tokens), SUM(cache_read_tokens) FROM inference_costs`,
	).Scan(&created, &read); err != nil {
		t.Fatalf("query inference_costs: %v", err)
	}
	if created != 1500 || read != 1500 {
		t.Fatalf("inference_costs cache tokens = (created=%d, read=%d), want (1500, 1500)", created, read)
	}
}
