package db

import (
	"context"
	"testing"
)

func TestBenchmarkSessionsExcludedFromMemoryCuration(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Seed one benchmark session and one normal chat session, each with a completed turn.
	seedTurn := func(sessionID, scopeKey, userMsgID, replyMsgID, prompt, reply string) {
		t.Helper()
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, 'default', ?, 'active')`,
			sessionID, scopeKey); err != nil {
			t.Fatalf("insert session %s: %v", sessionID, err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, 1000)`,
			userMsgID, sessionID, prompt); err != nil {
			t.Fatalf("insert user msg %s: %v", userMsgID, err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'assistant', ?, 2000)`,
			replyMsgID, sessionID, reply); err != nil {
			t.Fatalf("insert assistant msg %s: %v", replyMsgID, err)
		}
	}

	seedTurn("sess-bench", "benchmark:sess-bench", "m-bench-u", "m-bench-a",
		"Design a capability-based security model for a multi-tenant agent platform.",
		"Here is a capability-based security design.")
	seedTurn("sess-chat", "telegram:chat-42", "m-chat-u", "m-chat-a",
		"Remember that our release freeze starts on Friday.",
		"Noted: release freeze starts on Friday.")

	// 1. Episode summary curation must skip benchmark sessions while keeping normal chat turns.
	episodes, err := NewEpisodeSummaryRepository(store).PendingEpisodes(ctx, 20, 3, 0)
	if err != nil {
		t.Fatalf("PendingEpisodes: %v", err)
	}
	var sawChat bool
	for _, ep := range episodes {
		if ep.SessionID == "sess-bench" {
			t.Fatalf("PendingEpisodes returned benchmark session %q; benchmark turns must not be summarized into durable memory", ep.SessionID)
		}
		if ep.SessionID == "sess-chat" {
			sawChat = true
		}
	}
	if !sawChat {
		t.Fatal("negative control failed: PendingEpisodes did not return normal chat session")
	}

	// 2. Fact extraction must skip benchmark sessions while keeping normal chat turns.
	facts, err := NewFactRepository(store).PendingFactUnits(ctx, 20, 3, false)
	if err != nil {
		t.Fatalf("PendingFactUnits: %v", err)
	}
	sawChat = false
	for _, f := range facts {
		if f.SessionID == "sess-bench" {
			t.Fatalf("PendingFactUnits returned benchmark session %q; benchmark turns must not enter fact extraction", f.SessionID)
		}
		if f.SessionID == "sess-chat" {
			sawChat = true
		}
	}
	if !sawChat {
		t.Fatal("negative control failed: PendingFactUnits did not return normal chat session")
	}

	// 3. Correction capture must skip benchmark sessions while keeping normal chat turns.
	corrections, err := NewCorrectionRepository(store).PendingCorrections(ctx, 20, 3)
	if err != nil {
		t.Fatalf("PendingCorrections: %v", err)
	}
	sawChat = false
	for _, c := range corrections {
		if c.SessionID == "sess-bench" {
			t.Fatalf("PendingCorrections returned benchmark session %q", c.SessionID)
		}
		if c.SessionID == "sess-chat" {
			sawChat = true
		}
	}
	if !sawChat {
		t.Fatal("negative control failed: PendingCorrections did not return normal chat session")
	}

	// 4. Agency rule extraction must skip benchmark sessions while keeping normal chat turns.
	proposals, err := NewAgencyRuleProposalsRepository(store).PendingMessages(ctx, 20)
	if err != nil {
		t.Fatalf("PendingMessages: %v", err)
	}
	sawChat = false
	for _, p := range proposals {
		if p.SessionID == "sess-bench" {
			t.Fatalf("AgencyRuleProposalsRepository.PendingMessages returned benchmark session %q", p.SessionID)
		}
		if p.SessionID == "sess-chat" {
			sawChat = true
		}
	}
	if !sawChat {
		t.Fatal("negative control failed: AgencyRuleProposalsRepository.PendingMessages did not return normal chat session")
	}

	// 5. Agency rule extraction must also skip internal agency/cron/non-interactive sessions
	// so synthetic system/agency prompts are never scanned as principal standing rules.
	for _, internal := range []struct {
		id, scope string
		nonInt    int
	}{
		{"sess-agency", "agency:eval:1", 0},
		{"sess-cron", "cron:job-1", 0},
		{"sess-nonint", "telegram:nonint", 1},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, non_interactive) VALUES (?, 'agent-1', ?, 'active', ?)`,
			internal.id, internal.scope, internal.nonInt); err != nil {
			t.Fatalf("insert internal session %s: %v", internal.id, err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'user', 'Scope: memory Action class: internal prompt')`,
			"msg-"+internal.id, internal.id); err != nil {
			t.Fatalf("insert internal message %s: %v", internal.id, err)
		}
	}
	proposals2, err := NewAgencyRuleProposalsRepository(store).PendingMessages(ctx, 50)
	if err != nil {
		t.Fatalf("PendingMessages (internal scope check): %v", err)
	}
	for _, p := range proposals2 {
		if p.SessionID == "sess-agency" || p.SessionID == "sess-cron" || p.SessionID == "sess-nonint" {
			t.Fatalf("PendingMessages returned internal/non-interactive session %q", p.SessionID)
		}
	}
}
