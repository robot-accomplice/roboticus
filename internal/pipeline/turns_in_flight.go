// Code organization: part of package pipeline, split by responsibility (~500-line cap).
package pipeline

import "sync/atomic"

// turnsInFlight counts the turns Run is executing in this process: chat, cron, API and agency
// turns alike, since each one goes through Run. Background model work (memory consolidation and
// curation) waits while it is above zero. On a single-slot local server that work takes the slot
// between a turn's calls, and the turn's next call re-reads its whole prompt (recorded 2026-12-08:
// 6 full re-reads in cron turns, when only chat-channel turns were counted).
var turnsInFlight atomic.Int64

// TurnsInFlight returns how many turns Run is executing now.
func TurnsInFlight() int64 { return turnsInFlight.Load() }
