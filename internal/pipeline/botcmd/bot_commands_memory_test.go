package botcmd

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

func TestCmdMemory_NoArgs(t *testing.T) {
	h := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "", sess)
	if result == nil || result.Content == "" {
		t.Error("empty args should return usage help")
	}
}

func TestCmdMemory_NoStore(t *testing.T) {
	h := NewBotCommandHandler(nil, nil) // no store
	sess := session.New("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "stats", sess)
	if result == nil {
		t.Fatal("should return result")
	}
	if result.Content == "" {
		t.Error("should say memory unavailable")
	}
}

func TestCmdMemory_UnknownSubcommand(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "foobar", sess)
	if result == nil {
		t.Fatal("should return result")
	}
}

func TestCmdMemory_SearchNoQuery(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "search", sess)
	if result == nil {
		t.Fatal("should return usage")
	}
}

func TestCmdMemory_SearchEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, _ := h.cmdMemory(context.Background(), "search   ", sess)
	if result == nil {
		t.Fatal("should return usage for empty query")
	}
}

func TestCmdMemoryStats(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, err := h.cmdMemoryStats(context.Background(), sess)
	if err != nil {
		t.Fatalf("cmdMemoryStats: %v", err)
	}
	if result == nil || result.Content == "" {
		t.Error("should return stats")
	}
}

func TestCmdMemorySearch(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")

	// Insert some test data.
	_, _ = store.ExecContext(context.Background(),
		`INSERT INTO episodic_memory (id, agent_id, content, embedding, event_type)
		 VALUES (?, ?, ?, zeroblob(16), 'test')`,
		db.NewID(), "a1", "Hello world test data for search")

	result, err := h.cmdMemorySearch(context.Background(), "test", sess)
	if err != nil {
		t.Fatalf("cmdMemorySearch: %v", err)
	}
	if result == nil || result.Content == "" {
		t.Error("should return search results")
	}
}

func TestCmdMemorySearch_NoResults(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, err := h.cmdMemorySearch(context.Background(), "xyznonexistent", sess)
	if err != nil {
		t.Fatalf("cmdMemorySearch: %v", err)
	}
	if result == nil {
		t.Fatal("should return result even with no matches")
	}
}

// Test the /memory command through TryHandle to cover the full dispatch path.
func TestBotCommand_MemoryStats_ViaTryHandle(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, ok := h.TryHandle(context.Background(), "/memory stats", sess)
	if !ok {
		t.Error("should match /memory command")
	}
	if result == nil || result.Content == "" {
		t.Error("should return memory stats")
	}
}

func TestBotCommand_MemorySearch_ViaTryHandle(t *testing.T) {
	store := testutil.TempStore(t)
	h := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "a1", "Bot")
	result, ok := h.TryHandle(context.Background(), "/memory search hello", sess)
	if !ok {
		t.Error("should match /memory command")
	}
	if result == nil || result.Content == "" {
		t.Error("should return search results")
	}
}
