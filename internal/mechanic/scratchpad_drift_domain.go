package mechanic

import (
	"context"
	"fmt"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DomainScratchpadDrift is the AUTO-APPLY half of scratchpad lifecycle maintenance.
//
// WHY IT IS A SEPARATE DOMAIN (KOP-111 (#345)): the risk tier is a property of a DOMAIN, and scratchpad
// maintenance contains two genuinely different risks under one name.
//
// Distillation writes to permanent memory and husk reclaim destroys data, so propose-only is right
// for those: the operator looks before deciding. But archiving an ORPHANED or STRANDED pad only
// MOVES a row into scratchpad_archive -- it deletes nothing, and the pad stays readable by its
// session id. Holding that behind `--apply --confirm` meant it never ran unattended, which for an
// orphaned pad is unbounded growth: the expiry sweep JOINs sessions, so a pad whose session row is
// gone is simultaneously unreachable and immortal, and working_memory is age-exempt so nothing else
// catches it either.
//
// The retention registry claimed working_memory's lifecycle was "owned by session-orphan +
// agency-churn repair". Neither touches scratchpad rows: the churn repair matches only
// `content LIKE 'tool-fact: %'` and unresolved questions, and session-orphan cleanup DELIBERATELY
// does not cascade into working_memory (a test asserts orphaned rows survive). A classification
// naming a mechanism that does not do the job is worse than an honest "unbounded", because it reads
// as coverage. This domain is what makes that entry true.
const DomainScratchpadDrift = "scratchpad-drift"

// scratchpadDriftDomain archives pads that have drifted out of a reachable lifecycle.
type scratchpadDriftDomain struct {
	store *db.Store
	cfg   *core.Config
}

func (d scratchpadDriftDomain) Name() string { return DomainScratchpadDrift }

// TierAutoApply: every repair here MOVES rows and destroys nothing, which is the tier's contract.
func (d scratchpadDriftDomain) Tier() RiskTier { return TierAutoApply }

// ScratchpadDriftAnalysis is the typed Detail: what drifted, and what was recovered.
type ScratchpadDriftAnalysis struct {
	OrphanedArchived int `json:"orphaned_archived"`
	StrandedArchived int `json:"stranded_archived"`
}

func (d scratchpadDriftDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.store == nil || d.cfg == nil {
		return report, nil
	}
	analysis := ScratchpadDriftAnalysis{}

	// Honour `apply` rather than repairing unconditionally. For TierAutoApply the runner passes true
	// on every pass, so this changes nothing today -- but a domain that mutates regardless of what
	// the tier decided is exactly the kind of thing that makes a later tier change silently inert,
	// and the first draft of this file did precisely that.
	if !apply {
		if n, err := orphanedScratchpadCount(ctx, d.store); err == nil && n > 0 {
			report.Proposed = append(report.Proposed, Action{
				Summary:  fmt.Sprintf("archive %d live scratchpad entr%s whose session no longer exists", n, entryPlural(n)),
				Reversal: "the entries are moved to scratchpad_archive, not deleted",
			})
		}
		report.Detail = analysis
		return report, nil
	}

	// An orphan is the worse of the two: with its session row gone, nothing else can ever reach it.
	orphans := scratchpadDomain{store: d.store, cfg: d.cfg}
	n, err := orphans.archiveWhere(ctx,
		`NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = w.session_id)`, "orphaned: session no longer exists")
	analysis.OrphanedArchived = n
	if err != nil {
		report.Failed = append(report.Failed, Action{Summary: "archive orphaned scratchpad entries", Error: err.Error()})
	} else if n > 0 {
		report.Applied = append(report.Applied, Action{
			Summary:  fmt.Sprintf("archived %d live scratchpad entr%s whose session no longer exists", n, entryPlural(n)),
			Reversal: "the entries were moved to scratchpad_archive, not deleted; they remain readable by their session id",
		})
	}

	// Stranded: the session ended but the archive step did not run or did not finish.
	mm := memory.NewManager(memory.Config{}, d.store)
	n, err = mm.ArchiveExpiredScratchpads(ctx)
	analysis.StrandedArchived = n
	if err != nil {
		report.Failed = append(report.Failed, Action{Summary: "archive stranded scratchpad entries", Error: err.Error()})
	} else if n > 0 {
		report.Applied = append(report.Applied, Action{
			Summary:  fmt.Sprintf("archived %d live scratchpad entr%s left on an expired or archived session", n, entryPlural(n)),
			Reversal: "the entries were moved to scratchpad_archive, not deleted",
		})
	}

	report.Detail = analysis
	if len(report.Failed) > 0 {
		report.Err = fmt.Errorf("scratchpad drift domain: %d repair(s) failed", len(report.Failed))
	}
	return report, nil
}

// orphanedScratchpadCount reports how many live pads have lost their session row. Used only for the
// propose-mode summary; the repair path recounts inside its own statement.
func orphanedScratchpadCount(ctx context.Context, store *db.Store) (int, error) {
	var n int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory w WHERE w.entry_type = ?
		   AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = w.session_id)`,
		memory.EntryScratchpad).Scan(&n)
	return n, err
}
