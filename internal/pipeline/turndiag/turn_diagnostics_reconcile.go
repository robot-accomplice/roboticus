package turndiag

import "sort"

// Turn time reconciliation (KOP-209): every millisecond of a turn's total is attributed to exactly
// one bucket by the PROVENANCE of the event that measured it.
//
//   - inference: model attempts (finished, failed or abandoned), summed by the attempt lifecycle.
//   - tool: the wall time covered by timed tool_call_finished events, as a union so that parallel
//     tools are not billed twice.
//   - framework stage: the gap a MILESTONE event carries, i.e. work the framework did between events.
//   - residual: total minus the three above. It is time no event measured: the gap before a timed
//     event starts, the tail after the last event, or a duration that was lost. It is SIGNED, so
//     double recording shows up as a negative value instead of being clamped away.
//
// WHY. Before this, consumers derived framework latency as total minus model minus tool. Any time
// nothing recorded was then reported as framework cost, so a lost tool duration and a slow stage
// read the same. A named, persisted residual makes unrecorded time visible and chaseable.

type turnTimeBuckets struct {
	ToolMs           int64
	FrameworkStageMs int64
	ResidualMs       int64
}

const toolCallFinishedEvent = "tool_call_finished"

func reconcileTurnTime(events []TurnDiagnosticEvent, totalMs, inferenceMs int64) turnTimeBuckets {
	var b turnTimeBuckets
	var tools [][2]int64
	for _, ev := range events {
		switch {
		case !ev.timed:
			b.FrameworkStageMs += ev.DurationMs
		case ev.Type == toolCallFinishedEvent:
			tools = append(tools, [2]int64{ev.AtMs, ev.AtMs + ev.DurationMs})
		}
	}
	b.ToolMs = unionLengthMs(tools)
	b.ResidualMs = totalMs - inferenceMs - b.ToolMs - b.FrameworkStageMs
	return b
}

func unionLengthMs(intervals [][2]int64) int64 {
	sort.Slice(intervals, func(i, j int) bool { return intervals[i][0] < intervals[j][0] })
	var total, curStart, curEnd int64
	open := false
	for _, iv := range intervals {
		if !open || iv[0] > curEnd {
			if open {
				total += curEnd - curStart
			}
			curStart, curEnd, open = iv[0], iv[1], true
			continue
		}
		if iv[1] > curEnd {
			curEnd = iv[1]
		}
	}
	if open {
		total += curEnd - curStart
	}
	return total
}

// applyReconciliation fills the reconciled buckets on a summary whose TotalMs and TotalInferenceMs
// are final for this snapshot. Caller must hold r.mu.
func (r *TurnDiagnosticsRecorder) applyReconciliation(summary *TurnDiagnosticSummary) {
	b := reconcileTurnTime(r.events, summary.TotalMs, summary.TotalInferenceMs)
	summary.ToolMs = b.ToolMs
	summary.FrameworkStageMs = b.FrameworkStageMs
	summary.ResidualMs = b.ResidualMs
}
