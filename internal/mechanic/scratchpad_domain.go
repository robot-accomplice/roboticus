// scratchpad_domain.go — Mechanic SCRATCHPAD domain (GH KOP-22 (#253)).
//
// Scratchpads are the one memory tier with a lifecycle that can get STUCK. Everything else either
// lives forever by design or is pruned on a clock. A pad is supposed to move active -> archived ->
// distilled -> reclaimed, and every one of those transitions has a way to fail quietly:
//
//   - its session is deleted and the pad is left behind, because working_memory is deliberately not
//     cascaded (its session_id is provenance, not ownership). The pad is then unreachable AND
//     immortal: nothing will ever expire it, because the expiry check joins the sessions table.
//   - its session expires but consolidation did not run, or errored past the archive step, so live
//     pads accumulate on dead sessions and keep feeding a context that should have moved on.
//   - it is archived but never distilled, so the durable value it holds is retained but never
//     routed anywhere, and eventually the retention window deletes it unread.
//   - it is distilled, its wisdom already routed out, but the husk is still carrying the full body.
//   - its tags are unparseable, which makes it invisible to the marking primitive that is the ONLY
//     way to query it.
//
// None of those surface as an error anywhere. They are exactly the class of silent state drift the
// mechanic exists to find, which is why this is a real analysis+repair domain and not a scheduler
// with a distillation pass bolted on. Detection runs on every `mechanic check`; repair is
// propose-only because every fix here mutates user-visible forensic data or writes into permanent
// memory.

package mechanic

import (
	"context"
	"encoding/json"
	"fmt"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DomainScratchpad is the stable domain name.
const DomainScratchpad = "scratchpad"

// distilledHuskRetentionRatio decides when a distilled husk's body may be reclaimed, as a fraction
// of the operator's archive window. A husk whose wisdom is already routed out and recorded no
// longer needs its full body for audit as long as the routing record survives, so it is reclaimed
// EARLIER than an undistilled pad -- but not immediately, because the whole point of leaving the
// body in place at distillation time is that the routing can be checked against its source.
const distilledHuskRetentionRatio = 2

// scratchpadDomain finds and repairs stuck scratchpad lifecycle state.
type scratchpadDomain struct {
	store *db.Store
	cfg   *core.Config
	// distiller is the OPTIONAL judgment seam for routing durable value out of archived pads. When
	// nil the domain still DETECTS the undistilled backlog and proposes it with a remediation, so
	// the backlog is visible rather than silently unserviced.
	distiller memory.ScratchpadDistiller
}

func (d scratchpadDomain) Name() string   { return DomainScratchpad }
func (d scratchpadDomain) Tier() RiskTier { return TierProposeOnly }

func (d scratchpadDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	return d.run(ctx, apply, nil)
}

// RepairSelected applies only the findings the operator accepted (selectiveRepairer).
func (d scratchpadDomain) RepairSelected(ctx context.Context, sel Selection) (DomainReport, error) {
	return d.run(ctx, true, sel)
}

// ScratchpadAnalysis is the typed Detail of a scratchpad domain pass: the ad-hoc state picture an
// operator gets from `mechanic check`, independent of whether anything was repaired.
type ScratchpadAnalysis struct {
	LivePads            int `json:"live_pads"`
	LiveTasks           int `json:"live_tasks"`
	ArchivedPads        int `json:"archived_pads"` // TOTAL rows in the archive, distilled or not
	DistilledPads       int `json:"distilled_pads"`
	OrphanedLivePads    int `json:"orphaned_live_pads"`     // session row is gone entirely
	StrandedLivePads    int `json:"stranded_live_pads"`     // session expired/archived, pad never archived
	UndistilledBacklog  int `json:"undistilled_backlog"`    // archived, never routed
	ReclaimableHusks    int `json:"reclaimable_husks"`      // distilled, body still held
	MalformedTagPads    int `json:"malformed_tag_pads"`     // tags unparseable => unqueryable
	ArchiveRetentionDay int `json:"archive_retention_days"` // the window in force
}

func (d scratchpadDomain) run(ctx context.Context, apply bool, sel Selection) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	analysis, err := d.analyze(ctx)
	if err != nil {
		report.Err = fmt.Errorf("scratchpad domain: analysis failed: %w", err)
		return report, report.Err
	}
	report.Detail = analysis

	d.handleOrphans(ctx, &report, analysis, apply, sel)
	d.handleStranded(ctx, &report, analysis, apply, sel)
	d.handleMalformedTags(ctx, &report, analysis, apply, sel)
	d.handleUndistilled(ctx, &report, analysis, apply, sel)
	d.handleHusks(ctx, &report, analysis, apply, sel)

	if len(report.Failed) > 0 {
		report.Err = fmt.Errorf("scratchpad domain: %d repair(s) failed", len(report.Failed))
	}
	return report, nil
}

// analyze builds the state picture. It is pure reads, so `mechanic check` is genuinely read-only.
func (d scratchpadDomain) analyze(ctx context.Context) (ScratchpadAnalysis, error) {
	a := ScratchpadAnalysis{ArchiveRetentionDay: d.archiveRetentionDays()}
	scalars := []struct {
		dst   *int
		query string
		args  []any
	}{
		{&a.LivePads, `SELECT COUNT(*) FROM working_memory WHERE entry_type = ?`, []any{memory.EntryScratchpad}},
		{&a.LiveTasks, `SELECT COUNT(DISTINCT task_id) FROM working_memory WHERE entry_type = ? AND task_id IS NOT NULL`, []any{memory.EntryScratchpad}},
		// TOTAL archive size, with no state filter. This was byte-identical to UndistilledBacklog
		// below, so the two fields were always equal and archived_pads could not report the thing
		// its name implies -- an operator computing archived_pads - distilled_pads, or watching
		// archive growth, got a wrong answer from a field sitting right next to distilled_pads.
		{&a.ArchivedPads, `SELECT COUNT(*) FROM scratchpad_archive`, nil},
		{&a.DistilledPads, `SELECT COUNT(*) FROM scratchpad_archive WHERE state = ?`, []any{memory.ScratchpadDistilled}},
		// A pad whose session row is GONE is both unreachable and immortal: the expiry sweep joins
		// sessions, so no join means no expiry, forever.
		{&a.OrphanedLivePads, `SELECT COUNT(*) FROM working_memory w WHERE w.entry_type = ?
		   AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = w.session_id)`, []any{memory.EntryScratchpad}},
		{&a.StrandedLivePads, `SELECT COUNT(*) FROM working_memory w
		   JOIN sessions s ON s.id = w.session_id
		  WHERE w.entry_type = ? AND s.status IN ('archived', 'expired')`, []any{memory.EntryScratchpad}},
		{&a.UndistilledBacklog, `SELECT COUNT(*) FROM scratchpad_archive WHERE state = ?`, []any{memory.ScratchpadArchived}},
	}
	for _, s := range scalars {
		if err := d.store.QueryRowContext(ctx, s.query, s.args...).Scan(s.dst); err != nil {
			return a, err
		}
	}
	husks, err := d.reclaimableHuskIDs(ctx)
	if err != nil {
		return a, err
	}
	a.ReclaimableHusks = len(husks)

	malformed, err := d.malformedTagIDs(ctx)
	if err != nil {
		return a, err
	}
	a.MalformedTagPads = len(malformed)
	return a, nil
}

func (d scratchpadDomain) archiveRetentionDays() int {
	if d.cfg != nil && d.cfg.Retention.ScratchpadArchiveDays > 0 {
		return d.cfg.Retention.ScratchpadArchiveDays
	}
	return core.DefaultScratchpadArchiveRetentionDays
}

// handleOrphans archives pads whose session no longer exists. Archiving (not deleting) is the fix
// for the same reason expiry archives: the pad may be the only surviving record of what a run did.
func (d scratchpadDomain) handleOrphans(ctx context.Context, report *DomainReport, a ScratchpadAnalysis, apply bool, sel Selection) {
	if a.OrphanedLivePads == 0 {
		return
	}
	const key = "scratchpad:orphaned-live-pads"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("archive %d live scratchpad entr%s whose session no longer exists (unreachable and never expiring)",
			a.OrphanedLivePads, entryPlural(a.OrphanedLivePads)),
		Reversal: "the entries are moved to scratchpad_archive, not deleted; they remain readable by their session id",
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	n, err := d.archiveWhere(ctx,
		`NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = w.session_id)`, "orphaned: session no longer exists")
	d.recordApply(report, action, n, err)
}

// handleStranded archives pads left live on a session that already expired. Their presence means
// consolidation's archive step did not run or did not finish.
func (d scratchpadDomain) handleStranded(ctx context.Context, report *DomainReport, a ScratchpadAnalysis, apply bool, sel Selection) {
	if a.StrandedLivePads == 0 {
		return
	}
	const key = "scratchpad:stranded-live-pads"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("archive %d live scratchpad entr%s on expired or archived sessions (the expiry sweep did not complete)",
			a.StrandedLivePads, entryPlural(a.StrandedLivePads)),
		Reversal: "the entries are moved to scratchpad_archive, not deleted",
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	mm := memory.NewManager(memory.Config{}, d.store)
	n, err := mm.ArchiveExpiredScratchpads(ctx)
	d.recordApply(report, action, n, err)
}

// handleMalformedTags clears tag values that cannot be parsed. Tags are the ONLY query handle a pad
// has, so an unparseable value does not merely lose a label: it makes the pad unfindable by the
// primitive that exists to find it. Clearing is honest (the marks are already lost); inventing
// replacements would fabricate classification.
func (d scratchpadDomain) handleMalformedTags(ctx context.Context, report *DomainReport, a ScratchpadAnalysis, apply bool, sel Selection) {
	if a.MalformedTagPads == 0 {
		return
	}
	const key = "scratchpad:malformed-tags"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("clear unparseable tags on %d scratchpad entr%s (unparseable marks make a pad unqueryable)",
			a.MalformedTagPads, entryPlural(a.MalformedTagPads)),
		Reversal: "only the corrupt tag value is cleared; the entry's content is untouched",
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	ids, err := d.malformedTagIDs(ctx)
	if err != nil {
		d.recordApply(report, action, 0, err)
		return
	}
	var fixed int
	for _, id := range ids {
		if _, err := d.store.ExecContext(ctx, `UPDATE working_memory SET tags = '' WHERE id = ?`, id); err != nil {
			d.recordApply(report, action, fixed, err)
			return
		}
		fixed++
	}
	d.recordApply(report, action, fixed, nil)
}

// handleUndistilled routes the durable value out of archived pads. Without a distiller the backlog
// is still PROPOSED, carrying the remediation: an unserviced backlog that nobody can see is how
// durable value ends up deleted unread when the retention window comes round.
func (d scratchpadDomain) handleUndistilled(ctx context.Context, report *DomainReport, a ScratchpadAnalysis, apply bool, sel Selection) {
	if a.UndistilledBacklog == 0 {
		return
	}
	const key = "scratchpad:undistilled-backlog"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("distil %d archived scratchpad entr%s, routing durable facts and lessons to their own stores",
			a.UndistilledBacklog, entryPlural(a.UndistilledBacklog)),
		Reversal: "each pad records what was routed and where (distillation_json); the pad body is retained so the routing can be audited against it",
	}
	if d.distiller == nil {
		// Not an error, but not silent either: state the consequence and the fix.
		action.Key = "" // informational: it cannot be auto-applied
		action.Remediation = "no distiller is configured, so archived scratchpads are never routed and their durable value is deleted unread when retention.scratchpad_archive_days elapses. Configure a model for maintenance distillation to service this backlog."
		report.Proposed = append(report.Proposed, action)
		return
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	mm := memory.NewManager(memory.Config{}, d.store)
	pads, err := d.undistilledPads(ctx)
	if err != nil {
		d.recordApply(report, action, 0, err)
		return
	}
	var done int
	for _, pad := range pads {
		if _, derr := mm.DistillArchivedScratchpad(ctx, d.distiller, pad); derr != nil {
			// Per-item resilience: one pad's extraction failure must not strand the rest of the
			// backlog, but it is recorded rather than swallowed.
			report.Failed = append(report.Failed, Action{
				Key:     key,
				Summary: "distil archived scratchpad " + pad.ID,
				Error:   derr.Error(),
			})
			continue
		}
		done++
	}
	if done > 0 {
		report.Applied = append(report.Applied, Action{
			Summary:  fmt.Sprintf("distilled %d archived scratchpad entr%s", done, entryPlural(done)),
			Reversal: action.Reversal,
		})
	}
}

// handleHusks reclaims the body of pads whose wisdom is already routed out. The ROUTING RECORD is
// kept: it is the audit trail of what the distillation claimed, and dropping it would leave durable
// memory holding entries whose provenance can no longer be checked.
func (d scratchpadDomain) handleHusks(ctx context.Context, report *DomainReport, a ScratchpadAnalysis, apply bool, sel Selection) {
	if a.ReclaimableHusks == 0 {
		return
	}
	const key = "scratchpad:distilled-husks"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("reclaim the body of %d distilled scratchpad entr%s past half the archive window (%d days)",
			a.ReclaimableHusks, entryPlural(a.ReclaimableHusks), d.archiveRetentionDays()/distilledHuskRetentionRatio),
		Reversal: "NOT reversible: the pad body is dropped. The routing record (what was distilled and where it went) is retained, as is the row itself.",
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	ids, err := d.reclaimableHuskIDs(ctx)
	if err != nil {
		d.recordApply(report, action, 0, err)
		return
	}
	var reclaimed int
	for _, id := range ids {
		if _, err := d.store.ExecContext(ctx,
			`UPDATE scratchpad_archive SET content = '[body reclaimed after distillation]' WHERE id = ?`, id); err != nil {
			d.recordApply(report, action, reclaimed, err)
			return
		}
		reclaimed++
	}
	d.recordApply(report, action, reclaimed, nil)
}

// undistilledPads loads the archived-but-unrouted backlog.
func (d scratchpadDomain) undistilledPads(ctx context.Context) ([]memory.ArchivedScratchpad, error) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT id, session_id, COALESCE(task_id, ''), content, state
		   FROM scratchpad_archive WHERE state = ? ORDER BY archived_at ASC`,
		memory.ScratchpadArchived)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []memory.ArchivedScratchpad
	for rows.Next() {
		var p memory.ArchivedScratchpad
		if err := rows.Scan(&p.ID, &p.SessionID, &p.TaskID, &p.Content, &p.State); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// reclaimableHuskIDs returns distilled pads whose body may be dropped.
func (d scratchpadDomain) reclaimableHuskIDs(ctx context.Context) ([]string, error) {
	days := d.archiveRetentionDays() / distilledHuskRetentionRatio
	if days <= 0 {
		return nil, nil
	}
	rows, err := d.store.QueryContext(ctx,
		fmt.Sprintf(`SELECT id FROM scratchpad_archive
		              WHERE state = ? AND content != ''
		                AND datetime(distilled_at) < datetime('now', '-%d days')`, days),
		memory.ScratchpadDistilled)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanIDs(rows)
}

// malformedTagIDs returns live pads whose tags cannot be parsed back into marks.
func (d scratchpadDomain) malformedTagIDs(ctx context.Context) ([]string, error) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT id, COALESCE(tags, '') FROM working_memory WHERE entry_type = ? AND COALESCE(tags, '') != ''`,
		memory.EntryScratchpad)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var bad []string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var tags []string
		if json.Unmarshal([]byte(raw), &tags) != nil {
			bad = append(bad, id)
		}
	}
	return bad, rows.Err()
}

// archiveWhere moves every live pad matching a predicate into the archive. The predicate is a
// fixed, in-code SQL fragment naming the alias w; it is never operator- or model-supplied.
func (d scratchpadDomain) archiveWhere(ctx context.Context, predicate, reason string) (int, error) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT DISTINCT w.session_id, COALESCE(w.task_id, '') FROM working_memory w
		  WHERE w.entry_type = ? AND w.task_id IS NOT NULL AND `+predicate,
		memory.EntryScratchpad)
	if err != nil {
		return 0, err
	}
	type scope struct{ session, task string }
	var scopes []scope
	for rows.Next() {
		var s scope
		if err := rows.Scan(&s.session, &s.task); err != nil {
			_ = rows.Close()
			return 0, err
		}
		scopes = append(scopes, s)
	}
	cerr := rows.Err()
	_ = rows.Close()
	if cerr != nil {
		return 0, cerr
	}
	mm := memory.NewManager(memory.Config{}, d.store)
	var moved int
	for _, s := range scopes {
		n, err := mm.ArchiveScratchpad(ctx, s.session, s.task, reason)
		moved += n
		if err != nil {
			return moved, err
		}
	}
	return moved, nil
}

// recordApply folds an apply outcome into the report: a failure becomes a Failed action carrying
// its cause (per-item resilience, fail loud), a success becomes an Applied action.
func (d scratchpadDomain) recordApply(report *DomainReport, action Action, n int, err error) {
	if err != nil {
		failed := action
		failed.Error = err.Error()
		report.Failed = append(report.Failed, failed)
		return
	}
	if n == 0 {
		return
	}
	applied := action
	applied.Key = ""
	report.Applied = append(report.Applied, applied)
}

func scanIDs(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]string, error) {
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func entryPlural(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
