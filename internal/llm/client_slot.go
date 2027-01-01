package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"
)

var localSlotCountCache sync.Map // baseURL -> int (0 = unsupported or single-slot)

// probeLocalSlotCount queries llama.cpp's GET /slots once per base URL and caches the
// slot count. Non-llama.cpp endpoints (Ollama, vLLM, cloud) or errors cache 0 so
// id_slot is omitted safely with zero repeated probe overhead.
func probeLocalSlotCount(ctx context.Context, client *Client) int {
	if client == nil || client.provider == nil || !client.provider.IsLocal || client.httpClient == nil {
		return 0
	}
	baseURL := strings.TrimRight(strings.TrimSpace(client.provider.URL), "/")
	if baseURL == "" {
		return 0
	}
	if cached, ok := localSlotCountCache.Load(baseURL); ok {
		return cached.(int)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/slots", nil)
	if err != nil {
		return 0
	}
	resp, err := client.httpClient.Do(httpReq)
	if err != nil {
		// Do not permanently cache transient startup/connection errors.
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		localSlotCountCache.Store(baseURL, 0)
		return 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return 0
	}
	var slots []struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(body, &slots); err != nil || len(slots) == 0 {
		localSlotCountCache.Store(baseURL, 0)
		return 0
	}
	localSlotCountCache.Store(baseURL, len(slots))
	return len(slots)
}

// resolveLocalCacheSlot maps a request's traffic class to a dedicated llama.cpp KV
// cache slot so background/agency/cron calls never evict warm interactive (voice or
// chat) slots.
//   - numSlots < 2: omit id_slot (false)
//   - numSlots == 2: interactive -> 0, background/agency/cron -> 1
//   - numSlots >= 3: listen -> 0, other interactive -> 1, background/agency/cron -> numSlots-1
func resolveLocalCacheSlot(numSlots int, channel, costSource, llmCaller string) (int, bool) {
	if numSlots < 2 {
		return 0, false
	}
	ch := strings.ToLower(strings.TrimSpace(channel))
	src := strings.ToLower(strings.TrimSpace(costSource))
	isBackground := src == CostSourceBackground || src == CostSourceAgency || src == CostSourceCron ||
		ch == "agency" || ch == "cron" || ch == "heartbeat" ||
		(llmCaller != "" && llmCaller != core.LLMCallerPipeline)
	if isBackground {
		return numSlots - 1, true
	}
	if numSlots == 2 {
		return 0, true
	}
	if ch == "listen" {
		return 0, true
	}
	return 1, true
}

// assignLocalCacheSlot populates req.CacheSlot on local OpenAI-compatible requests
// when the server exposes multiple llama.cpp KV slots.
func assignLocalCacheSlot(ctx context.Context, client *Client, req *Request) {
	if req == nil || req.CacheSlot != nil || client == nil || client.provider == nil || !client.provider.IsLocal {
		return
	}
	if serializerKindForFormat(client.provider.Format) != serializerOpenAICompatible {
		return
	}
	numSlots := probeLocalSlotCount(ctx, client)
	costSource, _ := CostSourceFromContext(ctx)
	if slot, ok := resolveLocalCacheSlot(numSlots, req.Channel, costSource, core.LLMCallerFromCtx(ctx)); ok {
		req.CacheSlot = &slot
	}
}
