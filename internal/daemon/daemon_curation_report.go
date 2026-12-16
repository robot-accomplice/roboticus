package daemon

import (
	"fmt"

	"github.com/rs/zerolog/log"

	agentmemory "kopos/internal/agent/memory"
)

// logCurationReport logs what one memory curation run did, at info when it changed something and
// at debug when it did nothing, and returns the heartbeat summary.
func logCurationReport(report agentmemory.ConsolidationReport) string {
	event := log.Info()
	if report.ImagesDescribed == 0 && report.FactsExtracted == 0 && report.SourceFactsExtracted == 0 && report.ReviewsExpired == 0 && report.ReviewsAnnounced == 0 && report.EntitiesTyped == 0 && report.EpisodesSummarized == 0 && report.FactsDecided == 0 && report.LessonsCaptured == 0 && report.RepliesRetired == 0 && report.Indexed == 0 &&
		report.Deduped == 0 && report.Promoted == 0 && report.Pruned == 0 {
		event = log.Debug()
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
