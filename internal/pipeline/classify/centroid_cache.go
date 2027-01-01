package classify

import (
	"sync"
	"sync/atomic"

	"roboticus/internal/llm"
)

// centroidCache holds one classifier's centroids, keyed by the embedding
// version that produced them. When the provider changes (the bundled sidecar
// binds after boot, or Rebind swaps the embedder), the version changes and the
// next read rebuilds the centroids, so they always match the width of the
// query vectors scored against them.
type centroidCache[T any] struct {
	mu    sync.Mutex
	entry atomic.Pointer[versionedCentroids[T]]
}

type versionedCentroids[T any] struct {
	version string
	value   T
}

// get returns the centroids for ec's current embedding version, building them
// once per version. The version is read before build, so a provider change
// during build makes the next read rebuild rather than keep a mixed set.
func (c *centroidCache[T]) get(ec *llm.EmbeddingClient, build func() T) T {
	version := ec.CurrentEmbeddingVersion()
	if e := c.entry.Load(); e != nil && e.version == version {
		return e.value
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entry.Load(); e != nil && e.version == version {
		return e.value
	}
	value := build()
	c.entry.Store(&versionedCentroids[T]{version: version, value: value})
	return value
}

// set stores value under ec's current embedding version. Tests use it to pin
// fixed centroids.
func (c *centroidCache[T]) set(ec *llm.EmbeddingClient, value T) {
	c.entry.Store(&versionedCentroids[T]{version: ec.CurrentEmbeddingVersion(), value: value})
}
