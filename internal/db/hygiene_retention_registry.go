package db

import (
	"context"
	"time"
)

// retentionRule declares a single age-based prune: rows in each Table whose CutoffColumn is older
// than the cutoff (now minus the effective retention) are DELETEd, optionally narrowed by
// ExtraWhere. It unifies the family of hand-rolled single-purpose age-prunes onto one executor so
// adding a prune is a declaration, not another bespoke DELETE. (Multi-op heals -- the state-flip
// UPDATEs like repairExpiredSessions/repairStuckPlannedDelegations -- and FK-ordered or
// reclassifying repairs stay bespoke; this covers only the single-predicate age-DELETE family.)
type retentionRule struct {
	Tables           []string // one set-based DELETE per table; counts are summed
	CutoffColumn     string   // the timestamp column compared against the cutoff
	ExtraWhere       string   // optional; AND-ed BEFORE the cutoff predicate (may contain ? placeholders)
	ExtraWhereArgs   []any    // bind args for ExtraWhere's placeholders, in order, before the cutoff arg
	RetentionDays    int      // 0 = use the caller's configurable retentionDays (the 0=AUTO convention)
	MinRetentionDays int      // floor (0 = no floor)
}

// effectiveRetentionDays resolves the rule's retention against the caller's configurable value and
// the floor. RetentionDays > 0 pins a fixed retention; RetentionDays == 0 takes the configurable
// value; the result is floored at MinRetentionDays so a misconfigured zero/negative retention
// degrades to the floor rather than wiping the table.
func effectiveRetentionDays(rule retentionRule, configurableRetentionDays int) int {
	days := rule.RetentionDays
	if days == 0 {
		days = configurableRetentionDays
	}
	if days < rule.MinRetentionDays {
		days = rule.MinRetentionDays
	}
	return days
}

// agedRowPredicate is the WHERE clause, with its args, that selects the rows of rule that are past
// their retention. Prune (DELETE) and payload clearing (UPDATE) share it, so both read one clock.
func agedRowPredicate(rule retentionRule, configurableRetentionDays int, now time.Time) (string, []any) {
	cutoff := now.AddDate(0, 0, -effectiveRetentionDays(rule, configurableRetentionDays)).UTC()
	// KOP-434: SQLite orders every INTEGER before every TEXT, so one text cutoff would match
	// every epoch-ms row. While columns move to INTEGER, a table can hold both forms; compare
	// each row with the cutoff of its own storage type.
	col := rule.CutoffColumn
	pred := "((typeof(" + col + ") = 'integer' AND " + col + " < ?) OR (typeof(" + col + ") = 'text' AND " + col + " < ?))"
	if rule.ExtraWhere != "" {
		pred = rule.ExtraWhere + " AND " + pred
	}
	return pred, append(append([]any{}, rule.ExtraWhereArgs...), EpochMs(cutoff), cutoff.Format("2006-01-02 15:04:05"))
}

// pruneByRetentionRule executes rule and returns the total rows removed across its tables. Each
// table is a single set-based DELETE, so the serialized writer is held only per statement --
// matching the per-statement contention discipline of the hand-rolled funcs it backs.
func (s *Store) pruneByRetentionRule(ctx context.Context, rule retentionRule, configurableRetentionDays int, now time.Time) (int64, error) {
	pred, args := agedRowPredicate(rule, configurableRetentionDays, now)
	var total int64
	for _, table := range rule.Tables {
		res, err := s.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+pred, args...)
		if err != nil {
			return total, err
		}
		if n, cErr := res.RowsAffected(); cErr == nil {
			total += n
		}
	}
	return total, nil
}
