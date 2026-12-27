package daemon

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeProgressAdapter struct {
	sent    []string
	edited  []string
	deleted []string
}

func (f *fakeProgressAdapter) SendProgressMessage(_ context.Context, _, text string) (string, error) {
	f.sent = append(f.sent, text)
	return "msg-1", nil
}

func (f *fakeProgressAdapter) EditProgressMessage(_ context.Context, _, _, text string) error {
	f.edited = append(f.edited, text)
	return nil
}

func (f *fakeProgressAdapter) DeleteProgressMessage(_ context.Context, _, msgID string) error {
	f.deleted = append(f.deleted, msgID)
	return nil
}

func TestTurnProgressRelay_StrictAntiNarrationGatesAndLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	adapter := &fakeProgressAdapter{}
	relay := newTurnProgressRelayWithClock(adapter, "telegram", "8086033392", func() time.Time { return now })
	ctx := context.Background()

	// Step 1 is always silent (no narration on single-step turns), even after 30s.
	now = now.Add(30 * time.Second)
	relay.OnStep(ctx, 1, "Let me check that.")
	if len(adapter.sent) != 0 {
		t.Fatalf("step 1 must stay silent, got sent=%v", adapter.sent)
	}

	// Reset clock to test elapsed threshold (< 15s stays silent even at step 2).
	relay.startedAt = now
	now = now.Add(10 * time.Second)
	relay.OnStep(ctx, 2, "Digging into internal packages.")
	if len(adapter.sent) != 0 {
		t.Fatalf("elapsed < 15s must stay silent, got sent=%v", adapter.sent)
	}

	// Code-fence / raw JSON / tool-call markup is never forwarded.
	now = now.Add(10 * time.Second) // 20s elapsed
	relay.OnStep(ctx, 2, "```json\n{\"name\":\"list_directory\",\"arguments\":{}}\n```")
	relay.OnStep(ctx, 2, `{"name":"read_file","arguments":{"path":"go.mod"}}`)
	if len(adapter.sent) != 0 {
		t.Fatalf("machine markup must stay silent, got sent=%v", adapter.sent)
	}

	// Valid narration at step 2 after 20s sends one progress message.
	relay.OnStep(ctx, 2, "Let me dig into the internal structure and key source files.")
	if len(adapter.sent) != 1 || adapter.sent[0] != "Let me dig into the internal structure and key source files." {
		t.Fatalf("expected 1 sent progress message, got %v", adapter.sent)
	}

	// Cooldown (< 20s) suppresses rapid follow-up edits.
	now = now.Add(10 * time.Second)
	relay.OnStep(ctx, 3, "Inspecting pipeline stages.")
	if len(adapter.edited) != 0 {
		t.Fatalf("cooldown must suppress rapid edit, got edited=%v", adapter.edited)
	}

	// Duplicate text after cooldown is also suppressed.
	now = now.Add(15 * time.Second) // 25s since last send
	relay.OnStep(ctx, 4, "Let me dig into the internal structure and key source files.")
	if len(adapter.edited) != 0 {
		t.Fatalf("duplicate text must be suppressed, got edited=%v", adapter.edited)
	}

	// Distinct narration after cooldown edits the same message in place.
	relay.OnStep(ctx, 4, "Reviewing memory and daemon subsystems.")
	if len(adapter.edited) != 1 || adapter.edited[0] != "Reviewing memory and daemon subsystems." {
		t.Fatalf("expected 1 edit, got %v", adapter.edited)
	}

	// Close deletes the temporary message cleanly.
	relay.Close(ctx)
	if len(adapter.deleted) != 1 || adapter.deleted[0] != "msg-1" {
		t.Fatalf("expected delete of msg-1 on Close, got %v", adapter.deleted)
	}

	// Further steps after Close are ignored.
	now = now.Add(30 * time.Second)
	relay.OnStep(ctx, 5, "Too late.")
	if len(adapter.sent) != 1 || len(adapter.edited) != 1 {
		t.Fatalf("post-Close updates must be ignored, got sent=%v edited=%v", adapter.sent, adapter.edited)
	}
}

func TestSanitizeTurnProgressText_TruncatesLongText(t *testing.T) {
	long := strings.Repeat("word ", 80)
	got := sanitizeTurnProgressText(long)
	if len(got) > turnProgressMaxChars+4 { // allow multi-byte ellipsis
		t.Fatalf("expected truncated text <= %d bytes, got %d", turnProgressMaxChars, len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix on truncated text, got %q", got)
	}
}
