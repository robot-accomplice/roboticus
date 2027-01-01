// Code organization: part of package llm, split from quality.go (~500-line cap).

package llm

import (
	"context"
	"roboticus/internal/db"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

type IntentClassKey struct {
	Model       string
	IntentClass string
}

// IntentQualityTracker extends QualityTracker with per-intent-class tracking.
// This enables the router to estimate quality for specific intent categories
// (e.g., "code", "creative", "math") rather than just per-model averages.
type IntentQualityTracker struct {
	mu         sync.RWMutex
	intents    map[IntentClassKey]*ringBuffer
	priors     map[IntentClassKey]float64 // model+intent cold-start priors
	baselines  map[string]float64         // intentClass → baseline quality
	windowSize int
}

// NewIntentQualityTracker creates an intent-class-aware quality tracker.
func NewIntentQualityTracker(windowSize int) *IntentQualityTracker {
	if windowSize <= 0 {
		windowSize = 50
	}
	return &IntentQualityTracker{
		intents:    make(map[IntentClassKey]*ringBuffer),
		priors:     make(map[IntentClassKey]float64),
		baselines:  make(map[string]float64),
		windowSize: windowSize,
	}
}

func canonicalIntentClassKey(model, intentClass string) IntentClassKey {
	return IntentClassKey{
		Model:       canonicalModelKey(model),
		IntentClass: strings.TrimSpace(strings.ToUpper(intentClass)),
	}
}

// RecordWithIntent adds a quality observation for a model + intent class pair.
func (iq *IntentQualityTracker) RecordWithIntent(model, intentClass string, score float64) {
	key := canonicalIntentClassKey(model, intentClass)
	if key.Model == "" || key.IntentClass == "" {
		return
	}
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}

	iq.mu.Lock()
	defer iq.mu.Unlock()

	rb, ok := iq.intents[key]
	if !ok {
		rb = newRingBuffer(iq.windowSize)
		iq.intents[key] = rb
	}
	rb.push(score)
}

// EstimatedQualityForIntent returns the windowed average quality for a
// model+intentClass pair. Falls back to the baseline for the intent class
// if no observations exist, or 0.5 if no baseline is set either.
func (iq *IntentQualityTracker) EstimatedQualityForIntent(model, intentClass string) float64 {
	key := canonicalIntentClassKey(model, intentClass)
	if key.Model == "" || key.IntentClass == "" {
		return 0.5
	}

	iq.mu.RLock()
	defer iq.mu.RUnlock()

	rb, ok := iq.intents[key]
	if ok && rb.count > 0 {
		return rb.average()
	}

	if prior, exists := iq.priors[key]; exists {
		return prior
	}

	// Fall back to baseline for this intent class.
	if baseline, exists := iq.baselines[key.IntentClass]; exists {
		return baseline
	}
	return 0.5
}

// EstimatedQualityForIntentTarget resolves the routed/provider-qualified alias
// set for a model and combines any matching intent evidence into one quality
// estimate. Falls back to priors/baselines when no observations exist.
func (iq *IntentQualityTracker) EstimatedQualityForIntentTarget(provider, model, intentClass string) float64 {
	keys := modelIdentityKeys(provider, model)
	intentClass = strings.TrimSpace(strings.ToUpper(intentClass))
	if len(keys) == 0 || intentClass == "" {
		return 0.5
	}

	iq.mu.RLock()
	defer iq.mu.RUnlock()

	var sum float64
	var count int
	seenObserved := make(map[IntentClassKey]struct{}, len(keys))
	for _, keyModel := range keys {
		key := IntentClassKey{Model: canonicalModelKey(keyModel), IntentClass: intentClass}
		if _, exists := seenObserved[key]; exists {
			continue
		}
		seenObserved[key] = struct{}{}
		rb, ok := iq.intents[key]
		if !ok || rb.count == 0 {
			continue
		}
		sum += rb.average() * float64(rb.count)
		count += rb.count
	}
	if count > 0 {
		return sum / float64(count)
	}

	seenPriors := make(map[IntentClassKey]struct{}, len(keys))
	for _, keyModel := range keys {
		key := IntentClassKey{Model: canonicalModelKey(keyModel), IntentClass: intentClass}
		if _, exists := seenPriors[key]; exists {
			continue
		}
		seenPriors[key] = struct{}{}
		if prior, exists := iq.priors[key]; exists {
			return prior
		}
	}
	if baseline, exists := iq.baselines[intentClass]; exists {
		return baseline
	}
	return 0.5
}

// ObservationCountForIntent returns the number of recorded observations for a
// model+intentClass pair.
func (iq *IntentQualityTracker) ObservationCountForIntent(model, intentClass string) int {
	key := canonicalIntentClassKey(model, intentClass)
	if key.Model == "" || key.IntentClass == "" {
		return 0
	}

	iq.mu.RLock()
	defer iq.mu.RUnlock()

	rb, ok := iq.intents[key]
	if !ok {
		return 0
	}
	return rb.count
}

// ObservationCountForIntentTarget resolves the routed/provider-qualified alias
// set for a model and sums matching intent-observation counts.
func (iq *IntentQualityTracker) ObservationCountForIntentTarget(provider, model, intentClass string) int {
	keys := modelIdentityKeys(provider, model)
	intentClass = strings.TrimSpace(strings.ToUpper(intentClass))
	if len(keys) == 0 || intentClass == "" {
		return 0
	}

	iq.mu.RLock()
	defer iq.mu.RUnlock()

	total := 0
	seen := make(map[IntentClassKey]struct{}, len(keys))
	for _, keyModel := range keys {
		key := IntentClassKey{Model: canonicalModelKey(keyModel), IntentClass: intentClass}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		rb, ok := iq.intents[key]
		if !ok {
			continue
		}
		total += rb.count
	}
	return total
}

// HasObservationsForIntent reports whether any quality data exists for the
// model+intentClass pair.
func (iq *IntentQualityTracker) HasObservationsForIntent(model, intentClass string) bool {
	return iq.ObservationCountForIntent(model, intentClass) > 0
}

// SeedFromBaselines sets cold-start priors for intent classes. These are used
// when no observations exist for a model+intentClass pair.
func (iq *IntentQualityTracker) SeedFromBaselines(baselines map[string]float64) {
	iq.mu.Lock()
	defer iq.mu.Unlock()

	for k, v := range baselines {
		k = strings.TrimSpace(strings.ToUpper(k))
		if k == "" {
			continue
		}
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		iq.baselines[k] = v
	}
}

// SeedFromExerciseResults warms the tracker from persisted benchmark/exercise
// observations so routing evidence reflects real exercised capability rather
// than only cold-start priors.
func (iq *IntentQualityTracker) SeedFromExerciseResults(ctx context.Context, store *db.Store) {
	if store == nil {
		return
	}

	scorecard := db.ExerciseScorecard(ctx, store)
	seeded := 0
	for _, entry := range scorecard {
		repeat := entry.Count
		if repeat <= 0 {
			repeat = 1
		}
		for i := 0; i < repeat; i++ {
			iq.RecordWithIntent(entry.Model, entry.IntentClass, entry.AvgQuality)
			seeded++
		}
	}

	if seeded > 0 {
		log.Info().Int("seeded", seeded).Msg("intent quality tracker: warm-started from exercise scorecard")
	}
}

// qualityFromResponse computes a weak online efficacy prior. This score must
// stay near-neutral because it is not grounded in user or verifier feedback.
// Structural failures are penalized, but concise valid responses are not.
func qualityFromResponse(resp *Response) float64 {
	if resp == nil {
		return 0
	}
	score := 0.55
	tokens := resp.Usage.OutputTokens
	if tokens <= 0 {
		content := strings.TrimSpace(resp.Content)
		if content == "" {
			return 0.15
		}
		tokens = EstimateTokens(content)
	}

	switch {
	case tokens < 4:
		score -= 0.20
	case tokens < 12:
		score -= 0.08
	case tokens <= 256:
		score += 0.05
	case tokens > 1024:
		score -= 0.05
	}

	switch resp.FinishReason {
	case FinishReasonLength:
		score -= 0.20
	case FinishReasonRepetition:
		score -= 0.35
	}

	if score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}
