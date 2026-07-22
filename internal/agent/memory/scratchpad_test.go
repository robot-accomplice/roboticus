package memory

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"roboticus/internal/db"
)

func scratchpadManager(t *testing.T) (*Manager, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/pad.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Manager{store: store}, context.Background()
}

// A pad round-trips and reads back in the order it was built: for a multi-stage run the sequence
// IS the state, so a set of unordered notes would not tell the agent where it got to.
func TestScratchpad_WriteReadPreservesOrder(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	for _, c := range []string{"first finding", "second finding", "third finding"} {
		if _, err := mm.WriteScratchpad(ctx, "s1", "t1", c, []string{"finding"}); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	pads, err := mm.ReadScratchpad(ctx, "s1", "t1", nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(pads) != 3 {
		t.Fatalf("got %d pads, want 3", len(pads))
	}
	for i, want := range []string{"first finding", "second finding", "third finding"} {
		if pads[i].Content != want {
			t.Errorf("pad[%d] = %q, want %q", i, pads[i].Content, want)
		}
	}
}

// A pad is task-scoped working memory. Without a task it has no defined death, which is exactly
// what turns ephemeral state into permanent landfill.
func TestScratchpad_RefusesToWriteWithoutATask(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	if _, err := mm.WriteScratchpad(ctx, "s1", "", "orphan", nil); err == nil {
		t.Error("a pad with no task has no expiry and must be refused")
	}
	if _, err := mm.WriteScratchpad(ctx, "", "t1", "orphan", nil); err == nil {
		t.Error("a pad with no session must be refused")
	}
}

// Tags are the marking primitive AND the query filter. Filtering is AND-semantics so a mark can
// narrow a surface rather than merely label it.
func TestScratchpad_TagsFilterTheSurface(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	writes := []struct {
		content string
		tags    []string
	}{
		{"the site map", []string{"linkmap", "web"}},
		{"a stray note", []string{"web"}},
		{"the plan", []string{"plan"}},
	}
	for _, w := range writes {
		if _, err := mm.WriteScratchpad(ctx, "s1", "t1", w.content, w.tags); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	got, err := mm.ReadScratchpad(ctx, "s1", "t1", []string{"linkmap", "web"})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || got[0].Content != "the site map" {
		t.Errorf("AND-filtered read = %+v, want only the site map", got)
	}
	// An unfiltered read still returns the whole surface.
	if all, _ := mm.ReadScratchpad(ctx, "s1", "t1", nil); len(all) != 3 {
		t.Errorf("unfiltered read = %d entries, want 3", len(all))
	}
}

// Tags are a SET: case and ordering must not create distinct marks, or the filter goes quietly
// lossy and a pad becomes unfindable by the mark it was written with.
func TestScratchpad_TagMarksAreCaseAndOrderInsensitive(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", "note", []string{"  LinkMap ", "web", "web"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := mm.ReadScratchpad(ctx, "s1", "t1", []string{"WEB", "linkmap"})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("normalized tags must still match, got %d entries", len(got))
	}
	if len(got[0].Tags) != 2 {
		t.Errorf("duplicate tags must collapse, got %v", got[0].Tags)
	}
}

// THE load-bearing requirement. An archived pad must never pollute a live turn: it has to be gone
// from ordinary retrieval, search, and context assembly, reachable only by an explicit forensic
// query naming the run. This is asserted against the REAL live readers, not a stand-in, because the
// whole design bet is that moving the row makes the guarantee structural rather than a predicate
// every present and future reader has to remember.
func TestScratchpad_ArchivedPadIsInvisibleToEveryLiveReader(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	const sid, tid = "s1", "t1"
	if _, err := mm.WriteScratchpad(ctx, sid, tid, "STALE PLAN from a previous run", []string{"plan"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if n, err := mm.ArchiveScratchpad(ctx, sid, tid, "task complete"); err != nil || n != 1 {
		t.Fatalf("archive: n=%d err=%v", n, err)
	}

	// 1. The scratchpad read itself.
	if pads, _ := mm.ReadScratchpad(ctx, sid, tid, nil); len(pads) != 0 {
		t.Errorf("archived pad still live in ReadScratchpad: %+v", pads)
	}
	// 2. The retrieval tier that feeds context assembly.
	retriever := &Retriever{store: mm.store, charsPerToken: 4}
	if got := retriever.retrieveWorkingMemory(ctx, sid, "plan", 4000); strings.Contains(got, "STALE PLAN") {
		t.Errorf("archived pad leaked into working-memory retrieval:\n%s", got)
	}
	// 3. The raw table: nothing for ANY reader, present or future, to find.
	var live int
	if err := mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE session_id = ?`, sid).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Errorf("archived pad still present in working_memory (%d rows) -- isolation is not structural", live)
	}

	// And it must still be reachable forensically: archiving preserves the record, it does not
	// destroy it. A pad from a failed run is the recorded state needed to root-cause that failure.
	archived, err := mm.LoadArchivedScratchpads(ctx, sid, tid)
	if err != nil {
		t.Fatalf("forensic load: %v", err)
	}
	if len(archived) != 1 || !strings.Contains(archived[0].Content, "STALE PLAN") {
		t.Fatalf("forensic record lost: %+v", archived)
	}
	if archived[0].State != ScratchpadArchived || archived[0].Reason != "task complete" {
		t.Errorf("archived pad = state %q reason %q, want archived/'task complete'", archived[0].State, archived[0].Reason)
	}
	if archived[0].CreatedAt.IsZero() {
		t.Error("the original creation time must survive archiving; it is forensic evidence")
	}
}

// The forensic path must NAME the run. A query that can sweep archives without a session id would
// reintroduce exactly the cross-run bleed the archive exists to prevent.
func TestScratchpad_ForensicLoadRequiresNamingTheRun(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", "run one state", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "done"); err != nil {
		t.Fatal(err)
	}
	got, err := mm.LoadArchivedScratchpads(ctx, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("an unnamed forensic query must return nothing, got %+v", got)
	}
	// A DIFFERENT session must not see it either.
	if other, _ := mm.LoadArchivedScratchpads(ctx, "s2", ""); len(other) != 0 {
		t.Errorf("archived pads must not cross sessions, got %+v", other)
	}
}

// Distillation marks WHERE the wisdom went and leaves the body in place. Marking and reclaiming are
// separate steps so a distillation can be audited against its source before the source is gone.
func TestScratchpad_DistillationIsAuditableAgainstItsSource(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", "the example-target.test link graph", []string{"linkmap"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "run ended"); err != nil {
		t.Fatal(err)
	}
	archived, _ := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if len(archived) != 1 {
		t.Fatalf("setup: got %d archived", len(archived))
	}
	routed := map[string]string{"structure": "vault:example-target.test-linkmap"}
	if err := mm.MarkScratchpadDistilled(ctx, archived[0].ID, routed); err != nil {
		t.Fatalf("mark distilled: %v", err)
	}
	after, _ := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if len(after) != 1 || after[0].State != ScratchpadDistilled {
		t.Fatalf("state = %+v, want distilled", after)
	}
	if !strings.Contains(after[0].Distillation, "example-target.test-linkmap") {
		t.Errorf("the distillation must record WHERE the wisdom went, got %q", after[0].Distillation)
	}
	if !strings.Contains(after[0].Content, "link graph") {
		t.Error("the source body must survive distillation so the routing can be audited against it")
	}
}

// A pad's DEATH: when the session's context ends, the pad is reclaimed from active duty. It must
// be ARCHIVED, never destroyed -- consolidation's inactive-working-memory sweep deletes
// working_memory rows for expired sessions outright, so ordering here is the whole guarantee that
// archive-not-delete is real rather than a promise the cleanup path quietly breaks.
func TestScratchpad_ExpiredSessionArchivesRatherThanDestroys(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	seed := func(sid, status string) {
		if _, err := mm.store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
			 VALUES (?, 'a', 'k', ?, datetime('now'), datetime('now'))`, sid, status); err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}
	seed("live", "active")
	seed("dead", "expired")
	if _, err := mm.WriteScratchpad(ctx, "live", "t-live", "still working on this", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.WriteScratchpad(ctx, "dead", "t-dead", "state from the failed run", []string{"linkmap"}); err != nil {
		t.Fatal(err)
	}

	// Run the REAL consolidation phase, not the archive call in isolation. The guarantee under
	// test is an ORDERING one -- pads are archived before the sweep that would delete them -- and
	// calling the archive directly would prove nothing about whether that ordering holds in the
	// path that actually runs.
	(&ConsolidationPipeline{}).phaseOrphanCleanup(ctx, mm.store)

	// The expired session's pad survives as forensic evidence...
	archived, _ := mm.LoadArchivedScratchpads(ctx, "dead", "")
	if len(archived) != 1 || !strings.Contains(archived[0].Content, "failed run") {
		t.Fatalf("expired pad was not preserved as a forensic record: %+v", archived)
	}
	if archived[0].Reason != "session expired" {
		t.Errorf("archive reason = %q, want 'session expired'", archived[0].Reason)
	}
	if len(archived[0].Tags) != 1 || archived[0].Tags[0] != "linkmap" {
		t.Errorf("marks must survive archiving (they are the forensic query filter), got %v", archived[0].Tags)
	}
	// ...and the LIVE session's pad is untouched. Expiry must not reach across sessions.
	if pads, _ := mm.ReadScratchpad(ctx, "live", "t-live", nil); len(pads) != 1 {
		t.Errorf("an active session's pad must not be archived, got %d entries", len(pads))
	}
}

// failingStore drives the archive path into the error branch the way production does: SQLite write
// contention on the single serialized writer, which this codebase treats as routine rather than
// exceptional.
type archiveFailure struct{ *Manager }

// THE defect the swarm caught: on archive failure the sweep ran anyway and DELETED the pads it had
// just failed to preserve -- inverting "expiry archives, never deletes" exactly under the condition
// that triggers it. The original test only proved the happy-path ordering, so it passed throughout.
func TestScratchpad_ArchiveFailureMustNotDestroyPads(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	if _, err := mm.store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('dead', 'a', 'k', 'expired', datetime('now'), datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.WriteScratchpad(ctx, "dead", "t1", "the only record of a failed run", nil); err != nil {
		t.Fatal(err)
	}

	// Make the archive INSERT fail while leaving the working_memory rows readable: drop the archive
	// table. ArchiveScratchpad's transaction then errors, which is the exact shape a busy-timeout
	// takes at this call site.
	if _, err := mm.store.ExecContext(ctx, `DROP TABLE scratchpad_archive`); err != nil {
		t.Fatal(err)
	}

	(&ConsolidationPipeline{}).phaseOrphanCleanup(ctx, mm.store)

	var survived int
	if err := mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = ? AND session_id = 'dead'`,
		EntryScratchpad).Scan(&survived); err != nil {
		t.Fatal(err)
	}
	if survived != 1 {
		t.Errorf("the pad was DESTROYED after archiving failed (%d survive, want 1): the sweep must not "+
			"run when the archive it depends on did not complete", survived)
	}
}

// The dedup check, the cap check and the write are ONE transaction (#352). They used to be three
// independent statements, so two concurrent parks for the same session and task could both pass the
// first two before either wrote.
//
// Racing N parks at one digest and demanding exactly one row is the assertion: it fails on
// check-then-act and passes on the transactional form.
func TestParkScratchpad_ConcurrentParksOfIdenticalContentWriteOneRow(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	const digest = "sha:deadbeefcafe"

	var start, done sync.WaitGroup
	start.Add(1)
	for i := 0; i < 8; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait()
			_, _ = mm.ParkScratchpad(ctx, "s1", "t1", "the same oversized payload",
				[]string{"tool-overflow", digest}, digest, 32)
		}()
	}
	start.Done()
	done.Wait()

	pads, err := mm.ReadScratchpad(ctx, "s1", "t1", nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(pads) != 1 {
		t.Errorf("%d rows written for one content address: concurrent parks both passed the dedup check before either wrote", len(pads))
	}
}

// The cap must hold under the same race, or a long-lived session parking many different payloads
// can exceed the bound that exists to keep the pad readable.
func TestParkScratchpad_CapHoldsUnderConcurrentParks(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	const cap = 4

	var start, done sync.WaitGroup
	start.Add(1)
	for i := 0; i < 12; i++ {
		done.Add(1)
		go func(n int) {
			defer done.Done()
			start.Wait()
			body := "payload " + strconv.Itoa(n)
			_, _ = mm.ParkScratchpad(ctx, "s1", "t1", body, []string{"tool-overflow"}, "", cap)
		}(i)
	}
	start.Done()
	done.Wait()

	pads, err := mm.ReadScratchpad(ctx, "s1", "t1", nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(pads) > cap {
		t.Errorf("%d entries parked against a cap of %d: concurrent parks both passed the cap check before either wrote", len(pads), cap)
	}
}

// A full task reports a TYPED error, so the caller can render an honest "the remainder could not be
// stored" notice instead of string-matching a message.
func TestParkScratchpad_FullTaskReturnsATypedError(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	for i := 0; i < 2; i++ {
		if _, err := mm.ParkScratchpad(ctx, "s1", "t1", "payload "+strconv.Itoa(i), nil, "", 2); err != nil {
			t.Fatalf("seed park %d: %v", i, err)
		}
	}
	_, err := mm.ParkScratchpad(ctx, "s1", "t1", "one too many", nil, "", 2)
	if !errors.Is(err, ErrScratchpadTaskFull) {
		t.Errorf("err = %v, want ErrScratchpadTaskFull; a caller cannot distinguish 'full' from 'broken' without it", err)
	}
}

// An already-parked digest is reported as such rather than as an error: the caller returns the
// EXISTING reference, which is what stops re-parking already-parked content from looping.
func TestParkScratchpad_DuplicateReportsAlreadyParkedNotAnError(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	const digest = "sha:abc123"

	if already, err := mm.ParkScratchpad(ctx, "s1", "t1", "body", []string{digest}, digest, 32); err != nil || already {
		t.Fatalf("first park: already=%v err=%v", already, err)
	}
	already, err := mm.ParkScratchpad(ctx, "s1", "t1", "body", []string{digest}, digest, 32)
	if err != nil {
		t.Fatalf("second park: %v", err)
	}
	if !already {
		t.Error("the duplicate was not reported as already parked; the caller would write a second copy")
	}
}
