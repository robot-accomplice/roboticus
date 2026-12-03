// Package inflight holds the registries of the turns that a pipeline has in flight: the dedup
// fingerprints, the task lifecycle states and the cancel functions. Each registry is safe for
// concurrent use.
package inflight

// Trackers is the set of in-flight registries for one pipeline. A nil member disables that
// registry: the pipeline checks each member before it uses it.
type Trackers struct {
	Dedup     *DedupTracker  // rejects a concurrent identical request
	Tasks     *TaskTracker   // records the lifecycle state of each turn's task
	Canceller *TurnCanceller // cancels a live turn by its id from outside the turn
}

// NewTrackers returns a Trackers value with all 3 registries ready to use.
func NewTrackers() Trackers {
	return Trackers{
		Dedup:     NewDedupTracker(defaultDedupTTL),
		Tasks:     NewTaskTracker(),
		Canceller: NewTurnCanceller(),
	}
}
