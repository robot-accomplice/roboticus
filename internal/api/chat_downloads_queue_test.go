package api

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestChatDownloadRegistry_Queue(t *testing.T) {
	r := &chatDownloadRegistry{}
	if r.active() {
		t.Fatal("a fresh registry must not be active")
	}
	if r.snapshot() != nil {
		t.Fatal("a fresh registry snapshot must be nil")
	}

	if !r.start("org/repo-a", "a.gguf") {
		t.Fatal("the first start must succeed")
	}
	if !r.active() {
		t.Fatal("must be active after start")
	}
	if r.start("org/repo-b", "b.gguf") {
		t.Fatal("a second concurrent start must be rejected (single slot)")
	}

	// Queue two behind the active download.
	if pos := r.enqueue(llm.GGUFSpec{Repo: "org/repo-b", File: "b.gguf"}, core.GGUFSpecConfig{Repo: "org/repo-b"}); pos != 1 {
		t.Fatalf("first enqueue position = %d, want 1", pos)
	}
	if pos := r.enqueue(llm.GGUFSpec{Repo: "org/repo-c", File: "c.gguf"}, core.GGUFSpecConfig{Repo: "org/repo-c"}); pos != 2 {
		t.Fatalf("second enqueue position = %d, want 2", pos)
	}

	// The snapshot surfaces the queued list for the UI.
	snap := r.snapshot()
	q, _ := snap["queued"].([]map[string]any)
	if len(q) != 2 || q[0]["file"] != "b.gguf" || q[1]["file"] != "c.gguf" {
		t.Fatalf("snapshot queued = %+v", q)
	}

	// Dequeue is FIFO — the drain hands the slot off in order.
	if item, ok := r.dequeue(); !ok || item.spec.File != "b.gguf" {
		t.Fatalf("first dequeue = %+v ok=%v, want b.gguf", item, ok)
	}
	if item, ok := r.dequeue(); !ok || item.spec.File != "c.gguf" {
		t.Fatalf("second dequeue = %+v, want c.gguf", item)
	}
	if _, ok := r.dequeue(); ok {
		t.Fatal("dequeue of an empty queue must return false")
	}
}
