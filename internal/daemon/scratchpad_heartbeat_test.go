package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func scratchpadHeartbeatDaemon(t *testing.T) (*Daemon, *db.Store, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/hb.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	return &Daemon{store: store, cfg: &cfg}, store, context.Background()
}

func seedStuckPad(t *testing.T, store *db.Store, ctx context.Context, sessionID, taskID string) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, task_id, entry_type, content, importance, tags)
		 VALUES (?, ?, ?, 'scratchpad', 'stranded work', 6, '')`,
		db.NewID(), sessionID, taskID); err != nil {
		t.Fatalf("seed pad: %v", err)
	}
}

// The behavioural half of #349. The gate next door proves the domain is REACHABLE from the
// heartbeat; this proves that reaching it produces a report the operator can act on.
//
// An orphaned pad is the worst of the stuck states: its session row is gone, and the expiry sweep
// JOINs sessions, so nothing can ever reach it again. On a daemon whose operator never runs the CLI
// these accumulated silently for the domain's entire existence.
func TestReportScratchpadAvailable_SurfacesStuckLifecycleState(t *testing.T) {
	d, store, ctx := scratchpadHeartbeatDaemon(t)
	seedStuckPad(t, store, ctx, "vanished-session", "t-orphan")

	summary := d.reportScratchpadAvailable(ctx)
	if summary == "" {
		t.Fatal("an orphaned, unreachable, immortal pad produced no heartbeat report")
	}
	if !strings.Contains(summary, "orphaned=1") {
		t.Errorf("the report must name WHICH stuck state was found, not just that something is wrong: %q", summary)
	}
}

// A healthy instance must stay quiet. A heartbeat line that appears every tick regardless of state
// is one an operator learns to skip, and then a real finding is invisible for a reason no code
// change will reveal.
func TestReportScratchpadAvailable_HealthyLifecycleIsSilent(t *testing.T) {
	d, store, ctx := scratchpadHeartbeatDaemon(t)
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('live', 'a', 'k', 'active', datetime('now'), datetime('now'))`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	seedStuckPad(t, store, ctx, "live", "t-live")

	if summary := d.reportScratchpadAvailable(ctx); summary != "" {
		t.Errorf("a live pad on a live session is not a finding; got %q", summary)
	}
}

// REPORT-ONLY is the contract for every propose-only domain on the heartbeat, and the scratchpad
// repairs MOVE and DELETE rows. A heartbeat that quietly archived an operator's pads would destroy
// the look-before-deciding the tier exists to provide.
//
// Mutation established what this actually pins: flipping Apply alone is NOT enough to make a
// propose-only domain act, because shouldApply requires opts.Apply AND opts.Confirmed. The
// protection is two-key by construction, and this test fails only when both are turned. That is
// worth stating rather than leaving as an unexamined green: a reader who assumed Apply alone was
// the guard would be wrong about where the safety lives.
func TestReportScratchpadAvailable_DoesNotRepair(t *testing.T) {
	d, store, ctx := scratchpadHeartbeatDaemon(t)
	seedStuckPad(t, store, ctx, "vanished-session", "t-orphan")

	before := countPads(t, store, ctx)
	_ = d.reportScratchpadAvailable(ctx)
	if after := countPads(t, store, ctx); after != before {
		t.Errorf("the heartbeat moved %d pad(s); it must only report (apply via `roboticus mechanic scratchpad`)", before-after)
	}
}

// An absent store or config is a boot-order condition, not a finding. Reporting on it would alarm
// on a daemon that is merely still starting.
func TestReportScratchpadAvailable_NoStoreIsSilentNotAnAlarm(t *testing.T) {
	if summary := (&Daemon{}).reportScratchpadAvailable(context.Background()); summary != "" {
		t.Errorf("a daemon with no store must be silent, got %q", summary)
	}
}

func countPads(t *testing.T, store *db.Store, ctx context.Context) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = 'scratchpad'`).Scan(&n); err != nil {
		t.Fatalf("count pads: %v", err)
	}
	return n
}
