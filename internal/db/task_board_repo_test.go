package db

import (
	"context"
	"testing"
)

// insertBoardTask inserts a durable/work-output task with an explicit updated_at
// modifier (SQLite datetime modifier, e.g. "-10 days" or "now") so age-filter
// behavior is testable.
func insertBoardTask(t *testing.T, s *Store, id, title, status, source, originSession, updatedModifier string) {
	t.Helper()
	if updatedModifier == "now" { // "now" is not a valid datetime modifier; use a no-op
		updatedModifier = "+0 days"
	}
	_, err := s.ExecContext(context.Background(),
		`INSERT INTO tasks (id, title, description, status, priority, source, origin_session_id, created_at, updated_at)
		 VALUES (?, ?, '', ?, 0, ?, ?, datetime('now', ?), datetime('now', ?))`,
		id, title, status, source, nullIfEmpty(originSession), updatedModifier, updatedModifier)
	if err != nil {
		t.Fatalf("insert board task %s: %v", id, err)
	}
}

func laneByKey(snap BoardSnapshot, key string) *BoardLane {
	for i := range snap.Lanes {
		if snap.Lanes[i].Key == key {
			return &snap.Lanes[i]
		}
	}
	return nil
}

func laneTaskIDs(lane *BoardLane) map[string]string { // id -> status column
	out := map[string]string{}
	if lane == nil {
		return out
	}
	for _, col := range lane.Columns {
		for _, tk := range col.Tasks {
			out[tk.ID] = col.Status
		}
	}
	return out
}

// TestBoardSnapshot_SwimlaneSeparation proves work_output tasks land ONLY in the
// Agent Work lane and durable tasks ONLY in Durable — never conflated (spec §1).
func TestBoardSnapshot_SwimlaneSeparation(t *testing.T) {
	s := testStore(t)
	repo := NewTaskBoardRepository(s)
	insertBoardTask(t, s, "wo1", "wrote a file", "in_progress", SourceWorkOutput, "sess-1", "now")
	insertBoardTask(t, s, "cron1", "cron repair", "pending", "scheduler", "", "now")
	insertBoardTask(t, s, "rev1", "swap done", "done", "revenue", "", "now")

	snap, err := repo.BoardSnapshot(context.Background(), BoardFilters{})
	if err != nil {
		t.Fatal(err)
	}
	agent := laneTaskIDs(laneByKey(snap, LaneAgentWork))
	durable := laneTaskIDs(laneByKey(snap, LaneDurable))

	if _, ok := agent["wo1"]; !ok {
		t.Errorf("work_output task missing from Agent Work lane")
	}
	if _, ok := durable["wo1"]; ok {
		t.Errorf("work_output task leaked into Durable lane")
	}
	if _, ok := durable["cron1"]; !ok {
		t.Errorf("durable cron task missing from Durable lane")
	}
	if _, ok := agent["cron1"]; ok {
		t.Errorf("durable task leaked into Agent Work lane")
	}
	if got := durable["rev1"]; got != "done" {
		t.Errorf("revenue task status column = %q, want done", got)
	}
}

// TestBoardSnapshot_SourceFilterIsolatesDurableButKeepsAgentWork proves the
// source filter restricts durable sub-sources while Agent Work stays visible.
func TestBoardSnapshot_SourceFilterIsolatesDurableButKeepsAgentWork(t *testing.T) {
	s := testStore(t)
	repo := NewTaskBoardRepository(s)
	insertBoardTask(t, s, "wo1", "deliverable", "in_progress", SourceWorkOutput, "sess-1", "now")
	insertBoardTask(t, s, "cron1", "cron", "pending", "scheduler", "", "now")
	insertBoardTask(t, s, "rev1", "revenue", "pending", "revenue", "", "now")

	snap, err := repo.BoardSnapshot(context.Background(), BoardFilters{Sources: []string{"scheduler"}})
	if err != nil {
		t.Fatal(err)
	}
	agent := laneTaskIDs(laneByKey(snap, LaneAgentWork))
	durable := laneTaskIDs(laneByKey(snap, LaneDurable))

	if _, ok := agent["wo1"]; !ok {
		t.Errorf("source filter must not hide Agent Work lane")
	}
	if _, ok := durable["cron1"]; !ok {
		t.Errorf("selected durable source 'scheduler' should be shown")
	}
	if _, ok := durable["rev1"]; ok {
		t.Errorf("unselected durable source 'revenue' should be hidden")
	}
	// Distinct sources offered for filtering must exclude work_output (it's a lane).
	for _, src := range snap.Sources {
		if src == SourceWorkOutput {
			t.Errorf("work_output must not be offered as a durable source filter option")
		}
	}
}

// TestBoardSnapshot_CompletedAgeFilter proves a terminal task aged past the
// window is hidden while a non-terminal task is always shown (spec §4 test 4).
func TestBoardSnapshot_CompletedAgeFilter(t *testing.T) {
	s := testStore(t)
	repo := NewTaskBoardRepository(s)
	insertBoardTask(t, s, "olddone", "done 10d ago", "done", "scheduler", "", "-10 days")
	insertBoardTask(t, s, "pend", "still pending", "pending", "scheduler", "", "-10 days")

	at7 := func() map[string]string {
		snap, err := repo.BoardSnapshot(context.Background(), BoardFilters{CompletedMaxAgeDays: 7})
		if err != nil {
			t.Fatal(err)
		}
		return laneTaskIDs(laneByKey(snap, LaneDurable))
	}()
	if _, ok := at7["olddone"]; ok {
		t.Errorf("done task updated 10d ago must be hidden at 7d age filter")
	}
	if _, ok := at7["pend"]; !ok {
		t.Errorf("pending task must always be shown regardless of age filter")
	}

	all, err := repo.BoardSnapshot(context.Background(), BoardFilters{CompletedMaxAgeDays: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := laneTaskIDs(laneByKey(all, LaneDurable))["olddone"]; !ok {
		t.Errorf("done task must be shown when age filter is 'all' (0)")
	}
}

// TestRecordWorkOutputTask_TerminalStatus proves each capture records a distinct
// TERMINAL task with the given status — Done (delivered) or Failed (not
// delivered) — because the agent has ceased that turn's work.
func TestRecordWorkOutputTask_TerminalStatus(t *testing.T) {
	s := testStore(t)
	repo := NewTaskBoardRepository(s)
	ctx := context.Background()

	doneSummary := `{"understood":"write a report","done":"wrote report.md","product":"report.md","location":"report.md"}`
	doneID, err := repo.RecordWorkOutputTask(ctx, "sess-9", "wrote report", "✓ delivered via write_file: report.md", "done", "Duncan", doneSummary, 12)
	if err != nil {
		t.Fatal(err)
	}
	failID, err := repo.RecordWorkOutputTask(ctx, "sess-9", "could not write", "nothing confirmed written", "failed", "Duncan", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if doneID == failID {
		t.Fatal("each capture is a distinct terminal task")
	}

	// agent + summary round-trip through the board snapshot (the card fields).
	snap, err := repo.BoardSnapshot(ctx, BoardFilters{})
	if err != nil {
		t.Fatal(err)
	}
	var found *BoardTask
	for li := range snap.Lanes {
		for ci := range snap.Lanes[li].Columns {
			for ti := range snap.Lanes[li].Columns[ci].Tasks {
				tk := &snap.Lanes[li].Columns[ci].Tasks[ti]
				if tk.ID == doneID {
					found = tk
				}
			}
		}
	}
	if found == nil {
		t.Fatal("done task missing from board snapshot")
	}
	if found.Agent != "Duncan" {
		t.Errorf("agent should round-trip, got %q", found.Agent)
	}
	if found.Summary != doneSummary {
		t.Errorf("summary should round-trip, got %q", found.Summary)
	}

	var status string
	if err := s.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=?`, doneID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "done" {
		t.Errorf("delivered capture should be done, got %q", status)
	}
	if err := s.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id=?`, failID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Errorf("not-delivered capture should be failed, got %q", status)
	}

	var count int
	if err := s.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tasks WHERE source=? AND origin_session_id=?`,
		SourceWorkOutput, "sess-9").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("each ceased-work capture is its own row, expected 2 got %d", count)
	}
}
