// instance_maturity.go — how much recorded activity an instance has, and whether that is enough
// for "this has never happened" to mean anything.
//
// Three domains gate on maturity (wiring, capability, loops) and each had, or was about to have,
// its own copy of the same COUNT. The number is load-bearing in a specific way: below it a
// detector must stay silent, so two copies drifting apart means the same instance is judged mature
// by one detector and young by another, and the operator sees findings that contradict each other
// on a single run.

package mechanic

import (
	"context"

	"roboticus/internal/db"
)

// recordedTurnCount reports how many turns this instance has recorded.
//
// An error yields 0, which reads as "not mature" and keeps every maturity-gated detector SILENT.
// That is the fail-safe direction: a detector that cannot establish maturity must not start
// accusing, and a nil store (a domain constructed without one) is the same answer.
func recordedTurnCount(ctx context.Context, store *db.Store) (int, error) {
	if store == nil {
		return 0, nil
	}
	var turns int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM turns`).Scan(&turns); err != nil {
		return 0, err
	}
	return turns, nil
}
