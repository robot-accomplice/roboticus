package llm

import (
	"context"
	"sync"
)

type embedCacheCtxKey struct{}

type embedCacheKey struct {
	version string
	task    EmbedTask
	text    string
}

type embedCache struct {
	mu      sync.Mutex
	entries map[embedCacheKey][]float32
}

// WithEmbedCache attaches a turn-scoped embedding memo table to ctx. Any EmbeddingClient.EmbedSingle
// calls sharing this context with the same (embedding version, task, text) reuse the first computed
// vector instead of issuing duplicate RPCs across classifiers and retrieval stages. Idempotent if
// ctx already carries a cache.
func WithEmbedCache(ctx context.Context) context.Context {
	if embedCacheFromContext(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, embedCacheCtxKey{}, &embedCache{
		entries: make(map[embedCacheKey][]float32, 8),
	})
}

func embedCacheFromContext(ctx context.Context) *embedCache {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(embedCacheCtxKey{}).(*embedCache)
	return c
}

func (c *embedCache) get(k embedCacheKey) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[k]
	if !ok {
		return nil, false
	}
	return append([]float32(nil), v...), true
}

func (c *embedCache) set(k embedCacheKey, v []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[k] = append([]float32(nil), v...)
}
