package daemon

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// consolidationChangedMemory reports whether a memory dreaming pass produced
// or updated any durable state. Shared by logCurationReport and the post-dreaming
// agency trigger (KOP-478) so both agree on what counts as a non-empty pass.
func consolidationChangedMemory(report agentmemory.ConsolidationReport) bool {
	return report.ImagesDescribed > 0 ||
		report.FactsExtracted > 0 ||
		report.SourceFactsExtracted > 0 ||
		report.ReviewsExpired > 0 ||
		report.ReviewsAnnounced > 0 ||
		report.EntitiesTyped > 0 ||
		report.EpisodesSummarized > 0 ||
		report.FactsDecided > 0 ||
		report.LessonsCaptured > 0 ||
		report.RepliesRetired > 0 ||
		report.Indexed > 0 ||
		report.Deduped > 0 ||
		report.Promoted > 0 ||
		report.Pruned > 0
}

// triggerAgencyAfterDreaming signals the running agency evaluation loop when a
// dreaming consolidation pass changed memory state (KOP-478). It is non-blocking:
// a size-1 buffered channel coalesces rapid triggers and guarantees post-dreaming
// checks never overlap with a cadence tick.
func (d *Daemon) triggerAgencyAfterDreaming(report agentmemory.ConsolidationReport) bool {
	if !consolidationChangedMemory(report) {
		return false
	}
	if d == nil || d.stopping.Load() || !d.agencyEvaluationEnabled() {
		return false
	}
	d.agencyLoopMu.Lock()
	ch := d.agencyTriggerCh
	d.agencyLoopMu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- struct{}{}:
		log.Info().
			Int("episodes_summarized", report.EpisodesSummarized).
			Int("facts_extracted", report.FactsExtracted).
			Int("indexed", report.Indexed).
			Int("promoted", report.Promoted).
			Msg("agency: queued initiative evaluation after memory dreaming")
		return true
	default:
		log.Debug().Msg("agency: post-dreaming trigger coalesced (evaluation already queued)")
		return false
	}
}

// backgroundInferenceDeferred reports whether daemon-initiated background LLM work
// (memory curation, idle review, agency evaluation) must yield to a live user turn
// or an in-flight `models exercise` benchmark run (#222).
func (d *Daemon) backgroundInferenceDeferred(ctx context.Context) (bool, string) {
	if pipeline.TurnsInFlight() > 0 {
		return true, "user turn in flight"
	}
	if d != nil && d.store != nil && db.HasRunningBenchmark(ctx, d.store, db.DefaultBenchmarkStaleAfter) {
		return true, "model exercise in progress"
	}
	return false, ""
}

func (d *Daemon) runPostDreamingAgencyEvaluation(ctx context.Context) {
	if deferred, reason := d.backgroundInferenceDeferred(ctx); deferred {
		log.Debug().Str("reason", reason).Msg("agency: post-dreaming initiative evaluation deferred")
		return
	}
	d.runAgencyEvaluation(ctx)
}

// logCurationReport logs what one memory curation run did, at info when it changed something and
// at debug when it did nothing, and returns the heartbeat summary.
func logCurationReport(report agentmemory.ConsolidationReport) string {
	event := log.Debug()
	if consolidationChangedMemory(report) {
		event = log.Info()
	}
	event.
		Int("images_described", report.ImagesDescribed).
		Int("facts_extracted", report.FactsExtracted).
		Int("source_facts", report.SourceFactsExtracted).
		Int("reviews_expired", report.ReviewsExpired).
		Int("reviews_announced", report.ReviewsAnnounced).
		Int("entities_typed", report.EntitiesTyped).
		Int("episodes_summarized", report.EpisodesSummarized).
		Int("facts_decided", report.FactsDecided).
		Int("lessons_captured", report.LessonsCaptured).
		Int("replies_retired", report.RepliesRetired).
		Int("indexed", report.Indexed).
		Int("deduped", report.Deduped).
		Int("promoted", report.Promoted).
		Int("pruned", report.Pruned).
		Msg("memory curation completed")
	return fmt.Sprintf("indexed=%d deduped=%d promoted=%d pruned=%d", report.Indexed, report.Deduped, report.Promoted, report.Pruned)
}
