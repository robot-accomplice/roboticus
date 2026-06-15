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
	models := []string{s.primary}
	models = append(models, s.fallbacks...)
	for _, m := range models {
		if m == "" {
			continue
		}
		hasQ := s.quality != nil && s.quality.HasObservations(m)
		hasL := s.latency != nil && s.latency.HasObservations(m)
		if !hasQ && !hasL {
			log.Info().Str("model", m).Msg("model has no performance data — run 'roboticus models exercise' to baseline it")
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

// resolveProviderChain returns the ordered list of provider names to try.
// Note: this returns a flat list of providers, NOT (provider, model) pairs.
// For inference, use the chain-building logic in completeWithFallback/Stream
// which properly pairs each provider with its correct model name.
func (s *Service) resolveProviderChain(providerHint string) []string {
	var chain []string

	// If the hint matches a provider name directly, use it first.
	if _, ok := s.providers[providerHint]; ok {
		chain = append(chain, providerHint)
	}

	// Add primary provider (extracted from "provider/model" format).
	if s.primary != "" {
		primaryProvider, _ := splitModelSpec(s.primary)
		if !contains(chain, primaryProvider) {
			if _, ok := s.providers[primaryProvider]; ok {
				chain = append(chain, primaryProvider)
			}
		}
	}

	// Add fallback providers.
	for _, fb := range s.fallbacks {
		fbProvider, _ := splitModelSpec(fb)
		if !contains(chain, fbProvider) {
			if _, ok := s.providers[fbProvider]; ok {
				chain = append(chain, fbProvider)
			}
		}
	}

	// Add any remaining providers as last resort.
	for name := range s.providers {
		if !contains(chain, name) {
			chain = append(chain, name)
		}
	}

	return chain
}

// CostMetadata holds additional metadata for cost recording.
