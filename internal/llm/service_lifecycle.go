// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"roboticus/internal/db"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

func (s *Service) IntentQuality() *IntentQualityTracker {
	if s == nil {
		return nil
	}
	return s.intentQuality
}

// Quality returns the quality tracker for external access (e.g., startup seeding).
func (s *Service) Quality() *QualityTracker {
	if s == nil {
		return nil
	}
	return s.quality
}

// Latency returns the latency tracker for external access.
func (s *Service) Latency() *LatencyTracker {
	if s == nil {
		return nil
	}
	return s.latency
}

// SeedStartup warms both quality and latency trackers from DB history.
// Called once at daemon startup.
func (s *Service) SeedStartup(ctx context.Context, store *db.Store) {
	if s == nil {
		return
	}
	if s.quality != nil {
		s.quality.SeedFromHistory(ctx, store)
	}
	if s.intentQuality != nil {
		s.intentQuality.SeedFromExerciseResults(ctx, store)
	}
	if s.latency != nil {
		s.latency.SeedFromHistory(ctx, store)
		s.latency.SeedFromExerciseResults(ctx, store)
	}

	// Log cold-start models that may need baselining.
	models := []string{s.Primary()}
	models = append(models, s.Fallbacks()...)
	for _, m := range models {
		if m == "" {
			continue
		}
		hasQ := s.quality != nil && s.quality.HasObservations(m)
		hasL := s.latency != nil && s.latency.HasObservations(m)
		if !hasQ && !hasL {
			log.Info().Str("model", m).Msg("model has no performance data; run 'roboticus models exercise' to baseline it")
		}
	}
}

// ResetQualityScores clears metascore quality observations. When model is empty,
// all observations are removed.
func (s *Service) ResetQualityScores(model string) int {
	if s == nil || s.quality == nil {
		return 0
	}
	if strings.TrimSpace(model) == "" {
		return s.quality.ClearAll()
	}
	return s.quality.ClearModel(model)
}

// Drain waits for all background workers (cost recording, etc.) to complete.
// Call in tests to prevent TempDir cleanup races.
func (s *Service) Drain(timeout time.Duration) {
	if s != nil && s.bgWorker != nil {
		s.bgWorker.Drain(timeout)
	}
}

// splitModelSpec parses "provider/model" format into (provider, model).
// If there's no slash, returns (spec, "") — the full spec as provider, empty model.
// Callers must check whether the returned "provider" is actually a registered
// provider name or a bare model name (see completeWithFallback for the pattern).
func splitModelSpec(spec string) (provider, model string) {
	if i := strings.Index(spec, "/"); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return spec, ""
}
