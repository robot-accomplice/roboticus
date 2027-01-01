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

// The behavioural half of KOP-115 (#349). The gate next door proves the domain is REACHABLE from the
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

// The propose-only half is still propose-only: distillation writes to permanent memory and husk
// reclaim destroys data, so those wait for `roboticus mechanic scratchpad`.
//
// The DRIFT half deliberately does not (KOP-111 (#345)). Archiving an orphaned pad only MOVES a row, and
// holding that behind --apply --confirm meant it never ran unattended -- which for an orphan is
// unbounded growth, since the expiry sweep JOINs sessions and working_memory is age-exempt. This
// test used to assert the heartbeat moved NOTHING; that assertion described the defect, so it is
// replaced rather than kept.
func TestReportScratchpadAvailable_ArchivesDriftButDoesNotDistill(t *testing.T) {
	d, store, ctx := scratchpadHeartbeatDaemon(t)
	seedStuckPad(t, store, ctx, "vanished-session", "t-orphan")

	if before := countPads(t, store, ctx); before != 1 {
		t.Fatalf("fixture: expected 1 live pad, got %d", before)
	}
	_ = d.reportScratchpadAvailable(ctx)

	if after := countPads(t, store, ctx); after != 0 {
		t.Errorf("the orphaned pad is still live (%d): nothing can ever reach it again, and nothing else prunes it", after)
	}
	// MOVED, not deleted: the pad is the recorded state behind whatever run abandoned it.
	var archived int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM scratchpad_archive`).Scan(&archived); err != nil {
		t.Fatal(err)
	}
	if archived != 1 {
		t.Errorf("archive holds %d rows, want 1: the pad was destroyed rather than archived, burning the forensic trail", archived)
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
