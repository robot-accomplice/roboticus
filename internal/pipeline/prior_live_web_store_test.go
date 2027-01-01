package pipeline

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestResolvePriorLiveWebTurnWithStore_UsesPersistedVerdictsWithoutReEmbedding(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-lw', 'default', 'telegram:1', 'active')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	insertMsg := func(id, content string, createdAt int64, leans *bool) {
		t.Helper()
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, 'sess-lw', 'user', ?, ?)`,
			id, content, createdAt); err != nil {
			t.Fatalf("insert msg %s: %v", id, err)
		}
		if leans != nil {
			if err := db.SetSessionMessageLiveWeb(ctx, store, id, *leans); err != nil {
				t.Fatalf("SetSessionMessageLiveWeb(%s): %v", id, err)
			}
		}
	}

	tTrue, tFalse := true, false
	insertMsg("m1", "What is the current weather in Geneva?", 1000, &tTrue)
	insertMsg("m2", "Thanks!", 2000, &tFalse)
	insertMsg("m3", "and tomorrow?", 3000, &tFalse)

	embedCalls := 0
	neverEmbed := func(string) bool {
		embedCalls++
		return false
	}

	got := resolvePriorLiveWebTurnWithStore(ctx, store, "sess-lw", "m3", neverEmbed, "and tomorrow?", []llm.Message{
		{Role: "user", Content: "What is the current weather in Geneva?"},
		{Role: "user", Content: "Thanks!"},
		{Role: "user", Content: "and tomorrow?"},
	})
	if got != "What is the current weather in Geneva?" {
		t.Fatalf("got = %q, want prior live-web message", got)
	}
	if embedCalls != 0 {
		t.Fatalf("expected 0 fallback embed calls when verdicts are persisted, got %d", embedCalls)
	}
}

func TestResolvePriorLiveWebTurnWithStore_RespectsLookbackBound(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('sess-lw-bound', 'default', 'telegram:2', 'active')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	// Put a live-web message older than maxPriorLiveWebLookback turns behind current.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at, leans_live_web)
		 VALUES ('m-old', 'sess-lw-bound', 'user', 'What is the weather in Bern?', 100, 1)`); err != nil {
		t.Fatalf("insert old live-web msg: %v", err)
	}
	for i := 0; i < maxPriorLiveWebLookback; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at, leans_live_web)
			 VALUES (?, 'sess-lw-bound', 'user', ?, ?, 0)`,
			fmt.Sprintf("m-%d", i), fmt.Sprintf("detour %d", i), int64(200+i)); err != nil {
			t.Fatalf("insert detour %d: %v", i, err)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at, leans_live_web)
		 VALUES ('m-cur', 'sess-lw-bound', 'user', 'and tomorrow?', 999, 0)`); err != nil {
		t.Fatalf("insert current msg: %v", err)
	}

	embedCalls := 0
	got := resolvePriorLiveWebTurnWithStore(ctx, store, "sess-lw-bound", "m-cur", func(string) bool {
		embedCalls++
		return true
	}, "and tomorrow?", nil)
	if got != "" {
		t.Fatalf("got = %q, want empty when live-web turn is older than maxPriorLiveWebLookback=%d", got, maxPriorLiveWebLookback)
	}
	if embedCalls != 0 {
		t.Fatalf("expected 0 embed calls when all lookback rows carry stored verdicts, got %d", embedCalls)
	}
}
