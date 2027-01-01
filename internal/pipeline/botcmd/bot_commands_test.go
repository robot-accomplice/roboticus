package botcmd

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

func TestBotCommandHandler_Match(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)

	tests := []struct {
		name      string
		input     string
		wantMatch bool
		wantIn    string // substring expected in response (lowercased)
	}{
		{"help command", "/help", true, "commands"},
		{"status command", "/status", true, "online"},
		{"tools command", "/tools", true, "not available"},
		{"skills command", "/skills", true, "not available"},
		{"model command", "/model", true, ""},     // llmSvc nil — just check it matches
		{"models command", "/models", true, ""},   // llmSvc nil — just check it matches
		{"breaker command", "/breaker", true, ""}, // llmSvc nil — just check it matches
		{"retry command", "/retry", true, "no previous"},
		{"whoami command", "/whoami", true, "session"},
		{"clear command", "/clear", true, "clear"},
		{"unknown command", "/nonexistent", false, ""},
		{"not a command", "hello world", false, ""},
		{"command with args", "/memory search weather", true, "memory"},
		{"empty input", "", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess := session.New("s1", "agent1", "TestBot")
			result, matched := handler.TryHandle(context.Background(), tt.input, sess)

			if matched != tt.wantMatch {
				t.Errorf("matched = %v, want %v", matched, tt.wantMatch)
			}
			if matched && result == nil {
				t.Fatal("matched but result is nil")
			}
			if matched && tt.wantIn != "" {
				lower := strings.ToLower(result.Content)
				if !strings.Contains(lower, tt.wantIn) {
					t.Errorf("content %q does not contain %q", result.Content, tt.wantIn)
				}
			}
		})
	}
}

func TestBotCommandHandler_RegisterCustom(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	handler.Register("ping", func(_ context.Context, _ string, s *session.Session) (*Reply, error) {
		return &Reply{SessionID: s.ID, Content: "pong"}, nil
	})

	sess := session.New("s1", "agent1", "TestBot")
	result, matched := handler.TryHandle(context.Background(), "/ping", sess)

	if !matched {
		t.Fatal("expected /ping to match")
	}
	if result.Content != "pong" {
		t.Errorf("content = %q, want %q", result.Content, "pong")
	}
}

// ── @bot_name stripping (Rust parity) ────────────────────────────────────────

func TestBotCommand_BotNameStripping(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")

	tests := []struct {
		input     string
		wantMatch bool
	}{
		{"/help@DuncanBot", true},
		{"/status@SomeBot", true},
		{"/model@bot reset", true},
		{"/nonexistent@bot", false},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			_, matched := handler.TryHandle(context.Background(), tt.input, sess)
			if matched != tt.wantMatch {
				t.Errorf("matched = %v, want %v for %q", matched, tt.wantMatch, tt.input)
			}
		})
	}
}

func TestBotCommand_Status_UsesTreasuryStateUSDCBalance(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO treasury_state (id, usdc_balance, native_balance, atoken_balance, survival_tier, updated_at)
		 VALUES (1, 42.50, 1.25, 7.00, 'stable', datetime('now'))`); err != nil {
		t.Fatalf("seed treasury_state: %v", err)
	}

	handler := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "agent1", "TestBot")
	result, matched := handler.TryHandle(context.Background(), "/status", sess)
	if !matched {
		t.Fatal("/status should match")
	}
	if !strings.Contains(result.Content, "wallet $42.50") {
		t.Fatalf("status content missing wallet line: %s", result.Content)
	}
}

func TestBotCommand_Status_UsesAuthoritativeCronTimestamp(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled)
		 VALUES ('job1', 'Job 1', 'agent1', 'cron', '* * * * *', '{}', 1)`); err != nil {
		t.Fatalf("seed cron job: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_runs (job_id, status, duration_ms, error_msg, timestamp)
		 VALUES ('job1', 'failed', 10, 'boom', unixepoch('now') * 1000)`); err != nil {
		t.Fatalf("seed cron run: %v", err)
	}

	handler := NewBotCommandHandler(nil, store)
	sess := session.New("s1", "agent1", "TestBot")
	result, matched := handler.TryHandle(context.Background(), "/status", sess)
	if !matched {
		t.Fatal("/status should match")
	}
	if !strings.Contains(result.Content, "cron 1 ran/24h (1 failed)") {
		t.Fatalf("status content missing cron line: %s", result.Content)
	}
}

// ── Authority gating (Rust parity) ───────────────────────────────────────────

func TestBotCommand_ModelSetRequiresOperator(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")
	sess.Authority = core.AuthorityPeer // Below Operator

	result, matched := handler.TryHandle(context.Background(), "/model openai/gpt-4o", sess)
	if !matched {
		t.Fatal("/model should match")
	}
	if !strings.Contains(result.Content, "operator authority") {
		t.Errorf("should deny Peer authority for /model set, got: %s", result.Content)
	}
}

// No session model override exists. An operator who asks for one must be told that, and how
// to change the model; a reply that confirmed the override was false.
func TestBotCommand_ModelSetTellsTheOperatorItCannot(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")
	sess.Authority = core.AuthorityOperator

	for _, in := range []string{"/model openai/gpt-4o", "/model reset"} {
		result, matched := handler.TryHandle(context.Background(), in, sess)
		if !matched {
			t.Fatalf("%s should match", in)
		}
		if strings.Contains(result.Content, "authority") || !strings.Contains(result.Content, "cannot be changed") ||
			strings.Contains(strings.ToLower(result.Content), "override set") || strings.Contains(strings.ToLower(result.Content), "cleared") {
			t.Errorf("%s: got %q", in, result.Content)
		}
	}
}

func TestBotCommand_ModelResetRequiresOperator(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")
	sess.Authority = core.AuthorityExternal

	result, matched := handler.TryHandle(context.Background(), "/model reset", sess)
	if !matched {
		t.Fatal("/model should match")
	}
	if !strings.Contains(result.Content, "operator authority") {
		t.Errorf("should deny External authority, got: %s", result.Content)
	}
}

func TestBotCommand_BreakerResetRequiresOperator(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")
	sess.Authority = core.AuthorityPeer

	result, matched := handler.TryHandle(context.Background(), "/breaker reset", sess)
	if !matched {
		t.Fatal("/breaker should match")
	}
	if !strings.Contains(result.Content, "operator authority") {
		t.Errorf("should deny Peer authority for breaker reset, got: %s", result.Content)
	}
}

// ── /retry ───────────────────────────────────────────────────────────────────

func TestBotCommand_RetryWithNoHistory(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")

	result, matched := handler.TryHandle(context.Background(), "/retry", sess)
	if !matched {
		t.Fatal("/retry should match")
	}
	if !strings.Contains(result.Content, "No previous response") {
		t.Errorf("should indicate no history, got: %s", result.Content)
	}
}

func TestBotCommand_RetryReplaysLastAssistant(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")
	sess.AddAssistantMessage("Here is the answer you asked for.", nil)

	result, matched := handler.TryHandle(context.Background(), "/retry", sess)
	if !matched {
		t.Fatal("/retry should match")
	}
	if result.Content != "Here is the answer you asked for." {
		t.Errorf("should replay last assistant message, got: %s", result.Content)
	}
}

// ── /help lists all commands ─────────────────────────────────────────────────

func TestBotCommand_HelpListsAllCommands(t *testing.T) {
	handler := NewBotCommandHandler(nil, nil)
	sess := session.New("s1", "agent1", "TestBot")

	result, matched := handler.TryHandle(context.Background(), "/help", sess)
	if !matched {
		t.Fatal("/help should match")
	}

	required := []string{"/help", "/status", "/model", "/models", "/breaker", "/retry",
		"/memory", "/tools", "/skills", "/whoami", "/clear"}
	for _, cmd := range required {
		if !strings.Contains(result.Content, cmd) {
			t.Errorf("/help output missing %q", cmd)
		}
	}
}
