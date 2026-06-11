package llm

import (
	"context"
	"testing"
)

func TestCache_PutAndGet(t *testing.T) {
	cfg := DefaultCacheConfig()
	cache := NewCache(cfg, nil, nil)

	req := &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "Explain how TCP congestion control works"}},
	}
	resp := &Response{
		ID:      "resp-1",
		Model:   "gpt-4",
		Content: "Hi there!",
		Usage:   Usage{InputTokens: 5, OutputTokens: 3},
	}

	cache.Put(context.Background(), req, resp)

	cached := cache.Get(context.Background(), req)
	if cached == nil {
		t.Fatal("should find cached response in L1")
	}
	if cached.Content != "Hi there!" {
		t.Errorf("cached content = %s", cached.Content)
	}
}

func TestCache_Miss(t *testing.T) {
	cfg := DefaultCacheConfig()
	cache := NewCache(cfg, nil, nil)

	req := &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "Describe the internals of a relational query planner"}},
	}

	cached := cache.Get(context.Background(), req)
	if cached != nil {
		t.Error("should miss for new query")
	}
}

func TestCache_StillWorksWithDisabledFlag(t *testing.T) {
	// Note: Enabled flag is for the caller to check. Cache itself always works.
	cfg := DefaultCacheConfig()
	cfg.Enabled = false
	cache := NewCache(cfg, nil, nil)

	req := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "Summarize the history of the printing press"}}}
	cache.Put(context.Background(), req, &Response{Content: "resp"})
	cached := cache.Get(context.Background(), req)
	// Cache always stores/retrieves — Enabled is for service-level gating.
	if cached == nil {
		t.Error("cache should still work; Enabled is a config hint, not an internal gate")
	}
}

func TestCache_DifferentRequests(t *testing.T) {
	cfg := DefaultCacheConfig()
	cache := NewCache(cfg, nil, nil)

	req1 := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "Explain how a hash table resolves collisions"}}}
	req2 := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "Explain how a binary search tree stays balanced"}}}

	cache.Put(context.Background(), req1, &Response{Content: "hi there, this is a sufficiently long reply"})
	if cache.Get(context.Background(), req2) != nil {
		t.Error("different request should miss")
	}
}

// The turn-collapse vector: the llm cache must not serve or store a response
// keyed by a context-dependent conversational turn (an affirmation whose correct
// answer depends on the pending action, not the words). This mirrors the pipeline
// semantic cache so the lower n-gram tier cannot resurrect the collapse.
func TestCache_BypassesContextDependentTurns(t *testing.T) {
	cache := NewCache(DefaultCacheConfig(), nil, nil)

	affirmation := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "yes please do"}}}
	cache.Put(context.Background(), affirmation, &Response{Content: "a stale context-free reply that is long enough to store"})
	if got := cache.Get(context.Background(), affirmation); got != nil {
		t.Fatalf("context-dependent turn must bypass the cache, got %q", got.Content)
	}

	// A self-contained query is still cacheable, so the bypass is targeted.
	factual := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "Explain how DNS recursive resolution works"}}}
	cache.Put(context.Background(), factual, &Response{Content: "a real cacheable answer with enough length"})
	if got := cache.Get(context.Background(), factual); got == nil {
		t.Fatal("self-contained query should remain cacheable")
	}
}

func TestDefaultCacheConfig_Values(t *testing.T) {
	cfg := DefaultCacheConfig()
	if cfg.TTL <= 0 {
		t.Error("TTL should be positive")
	}
	if cfg.MaxEntries <= 0 {
		t.Error("MaxEntries should be positive")
	}
}

func TestHashRequest_Deterministic(t *testing.T) {
	req := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "test"}}}
	h1 := hashRequest(req)
	h2 := hashRequest(req)
	if h1 != h2 {
		t.Error("hash should be deterministic")
	}
}

func TestHashRequest_Different(t *testing.T) {
	req1 := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "hello"}}}
	req2 := &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "world"}}}
	if hashRequest(req1) == hashRequest(req2) {
		t.Error("different requests should produce different hashes")
	}
}

func TestHashRequest_DifferentContentParts(t *testing.T) {
	req1 := &Request{Model: "gpt-4", Messages: []Message{{
		Role:         "user",
		ContentParts: []ContentPart{TextPart("Describe this."), ImageBase64Part(MediaTypeImageJPEG, "aW1hZ2UtMQ==")},
	}}}
	req2 := &Request{Model: "gpt-4", Messages: []Message{{
		Role:         "user",
		ContentParts: []ContentPart{TextPart("Describe this."), ImageBase64Part(MediaTypeImageJPEG, "aW1hZ2UtMg==")},
	}}}
	if hashRequest(req1) == hashRequest(req2) {
		t.Error("requests with different canonical media evidence should produce different hashes")
	}
}
