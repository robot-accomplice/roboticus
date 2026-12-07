// Code organization: part of package agent, split from context_request_assembly.go (~500-line cap).
package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// evidenceRecutLowWater is the share of the evidence budget a recut degrades down to. A recut
// breaks the prompt prefix once; the headroom it leaves is how many later calls append to the
// cached prompt before the next break. At 1.0 every call after the first overflow breaks (the
// recorded failure); lower values buy more appending calls at the cost of degrading more of the
// turn's older evidence earlier. With about 1k-token tool results against an 11k evidence budget,
// 0.6 gives about four appending calls per break.
const evidenceRecutLowWater = 0.6

// planEvidenceFloor returns how many of the turn's oldest evidence chunks this call ships stubbed
// and elided, and whether it moved the floor (a recut).
//
// WHY a floor kept across calls. selectHistory walks newest-first and degrades whatever no longer
// fits, so with a budget that is full the boundary moved by one chunk on every call and each call
// rewrote the turn's earlier steps. The local server reuses its prompt cache only up to the first
// changed message, so every call re-read the whole turn (recorded: 8 calls at about 100 s each on
// the 35B bars task, TestBuildRequest_OverflowingTurnMostlyAppends). The floor only rises within a
// turn: it is reused while the turn fits, and when it does not, it is raised in one step to
// evidenceRecutLowWater of the budget.
func (cb *ContextBuilder) planEvidenceFloor(session *Session, chunks []conversationChunk, latestUserChunkIdx, budget int) (EvidenceDegradeFloor, bool) {
	if session == nil || latestUserChunkIdx < 0 || latestUserChunkIdx >= len(chunks)-1 {
		return EvidenceDegradeFloor{}, false
	}
	turn := evidenceTurnKey(chunks[latestUserChunkIdx], latestUserChunkIdx)
	floor := session.EvidenceDegradeFloor()
	if floor.Turn != turn {
		floor = EvidenceDegradeFloor{Turn: turn}
	}

	// Oldest first. The newest chunk is never degraded here: selectHistory keeps it whole or
	// cuts it to fit (boundNewestEvidence).
	evidence := chunks[latestUserChunkIdx+1:]
	n := len(evidence)
	verbatim, stubbed := make([]int, n), make([]int, n)
	for k, chunk := range evidence {
		msgs, tokens := cb.renderChunk(chunk, latestUserChunkIdx+1+k, latestUserChunkIdx, StageVerbatim)
		verbatim[k] = tokens
		_, stubbed[k] = cb.stubChunkToolResults(msgs)
	}
	total := func(f EvidenceDegradeFloor) int {
		sum := 0
		for k := f.Elided; k < n; k++ {
			if k < f.Stubbed {
				sum += stubbed[k]
			} else {
				sum += verbatim[k]
			}
		}
		return sum
	}

	floor.Stubbed, floor.Elided = min(floor.Stubbed, n-1), min(floor.Elided, n-1)
	if total(floor) <= budget {
		session.SetEvidenceDegradeFloor(floor)
		return floor, false
	}
	target := int(float64(budget) * evidenceRecutLowWater)
	if verbatim[n-1] >= target {
		// The newest chunk alone fills the target. Degrading older steps cannot make room for it;
		// selectHistory cuts it to fit and keeps the older steps' records (boundNewestEvidence).
		session.SetEvidenceDegradeFloor(floor)
		return floor, false
	}
	for total(floor) > target && floor.Stubbed < n-1 {
		floor.Stubbed++
	}
	for total(floor) > target && floor.Elided < floor.Stubbed {
		floor.Elided++
	}
	session.SetEvidenceDegradeFloor(floor)
	return floor, true
}

// evidenceTurnKey identifies a turn by its latest user message and that message's position, so a
// floor recorded for one turn is never applied to the next.
func evidenceTurnKey(userChunk conversationChunk, idx int) string {
	h := sha256.New()
	for _, m := range userChunk.Messages {
		h.Write([]byte(m.Role))
		h.Write([]byte{0})
		h.Write([]byte(m.Content))
		h.Write([]byte{0})
	}
	return strconv.Itoa(idx) + ":" + hex.EncodeToString(h.Sum(nil)[:8])
}
