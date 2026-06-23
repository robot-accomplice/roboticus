package llm

import (
	"context"
	"testing"
	"time"
)

// The bundled local chat host declares MaxConcurrency = its llama-server slot
// count; acquireProviderSlot must bound in-flight requests to that, block the
// overflow until a slot frees, and respect context cancellation. Each test uses a
// distinct provider Name so the package-level per-provider semaphores don't bleed.

func TestAcquireProviderSlot_BoundsConcurrency(t *testing.T) {
	c, err := NewClient(&Provider{Name: "slot-bounds-test", URL: "http://x", Format: FormatOpenAI, IsLocal: true, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := c.acquireProviderSlot(context.Background())
	if err != nil {
		t.Fatalf("acquire 1: %v", err)
	}
	r2, err := c.acquireProviderSlot(context.Background())
	if err != nil {
		t.Fatalf("acquire 2: %v", err)
	}

	// With both slots held, a third acquire must block.
	done := make(chan struct{})
	go func() {
		r3, e := c.acquireProviderSlot(context.Background())
		if e == nil {
			r3()
		}
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("third acquire proceeded while both slots were held")
	case <-time.After(100 * time.Millisecond):
	}

	// Freeing a slot lets the third proceed.
	r1()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("third acquire did not proceed after a slot was released")
	}
	r2()
}

func TestAcquireProviderSlot_UncappedNeverBlocks(t *testing.T) {
	c, err := NewClient(&Provider{Name: "slot-uncapped-test", URL: "http://x", Format: FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	// No cap (every cloud provider): acquisitions never block even without release.
	for i := 0; i < 50; i++ {
		rel, e := c.acquireProviderSlot(context.Background())
		if e != nil {
			t.Fatalf("uncapped acquire %d: %v", i, e)
		}
		rel()
	}
}

func TestAcquireProviderSlot_RespectsContext(t *testing.T) {
	c, err := NewClient(&Provider{Name: "slot-ctx-test", URL: "http://x", Format: FormatOpenAI, IsLocal: true, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := c.acquireProviderSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer r1()

	// The only slot is held; a cancelled context must abort the wait, not hang.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.acquireProviderSlot(ctx); err == nil {
		t.Fatal("acquire on a full cap with a cancelled context should return the ctx error")
	}
}
