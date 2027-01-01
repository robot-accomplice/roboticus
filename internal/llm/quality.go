package llm

import (
	"context"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// QualityTracker maintains per-model sliding windows of quality observations
// to inform model routing decisions. Thread-safe via sync.RWMutex.
type QualityTracker struct {
	mu         sync.RWMutex
	models     map[string]*ringBuffer
	windowSize int
}

// ringBuffer is a fixed-size circular buffer of float64 observations.
type ringBuffer struct {
	data  []float64
	head  int // next write position
	count int // number of valid entries (0..cap)
}

func newRingBuffer(size int) *ringBuffer {
	return &ringBuffer{data: make([]float64, size)}
}

func (rb *ringBuffer) push(v float64) {
	rb.data[rb.head] = v
	rb.head = (rb.head + 1) % len(rb.data)
	if rb.count < len(rb.data) {
		rb.count++
	}
}

func (rb *ringBuffer) average() float64 {
	if rb.count == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < rb.count; i++ {
		sum += rb.data[i]
	}
	return sum / float64(rb.count)
}

// NewQualityTracker creates a tracker with the given sliding window size.
// If windowSize <= 0, it defaults to 100.
func NewQualityTracker(windowSize int) *QualityTracker {
	if windowSize <= 0 {
		windowSize = 100
	}
	return &QualityTracker{
		models:     make(map[string]*ringBuffer),
		windowSize: windowSize,
	}
}

// Record adds a quality observation for a model. Quality is clamped to [0.0, 1.0].
func (qt *QualityTracker) Record(model string, quality float64) {
	model = canonicalModelKey(model)
	if model == "" {
		return
	}
	if quality < 0 {
		quality = 0
	}
	if quality > 1 {
		quality = 1
	}

	qt.mu.Lock()
	defer qt.mu.Unlock()

	rb, ok := qt.models[model]
	if !ok {
		rb = newRingBuffer(qt.windowSize)
		qt.models[model] = rb
	}
	rb.push(quality)
}

// EstimatedQuality returns the windowed average quality for a model.
// Returns 0.5 (neutral) if no observations exist.
func (qt *QualityTracker) EstimatedQuality(model string) float64 {
	model = canonicalModelKey(model)
	if model == "" {
		return 0.5
	}
	qt.mu.RLock()
	defer qt.mu.RUnlock()

	rb, ok := qt.models[model]
	if !ok || rb.count == 0 {
		return 0.5
	}
	return rb.average()
}

// EstimatedQualityForTarget resolves the routed/provider-qualified aliases for a
// model and combines any matching historical evidence into one quality view.
func (qt *QualityTracker) EstimatedQualityForTarget(provider, model string) float64 {
	keys := modelIdentityKeys(provider, model)
	if len(keys) == 0 {
		return 0.5
	}
	qt.mu.RLock()
	defer qt.mu.RUnlock()

	var sum float64
	var count int
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		canonical := canonicalModelKey(key)
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		rb, ok := qt.models[canonical]
		if !ok || rb.count == 0 {
			continue
		}
		sum += rb.average() * float64(rb.count)
		count += rb.count
	}
	if count == 0 {
		return 0.5
	}
	return sum / float64(count)
}

// ObservationCount returns the number of recorded observations for a model.
func (qt *QualityTracker) ObservationCount(model string) int {
	model = canonicalModelKey(model)
	if model == "" {
		return 0
	}
	qt.mu.RLock()
	defer qt.mu.RUnlock()

	rb, ok := qt.models[model]
	if !ok {
		return 0
	}
	return rb.count
}

// ObservationCountForTarget resolves the routed/provider-qualified aliases for
// a model and sums the matching observation counts.
func (qt *QualityTracker) ObservationCountForTarget(provider, model string) int {
	keys := modelIdentityKeys(provider, model)
	if len(keys) == 0 {
		return 0
	}
	qt.mu.RLock()
	defer qt.mu.RUnlock()

	total := 0
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		canonical := canonicalModelKey(key)
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		rb, ok := qt.models[canonical]
		if !ok {
			continue
		}
		total += rb.count
	}
	return total
}

// HasObservations returns true if any quality data exists for this model.
func (qt *QualityTracker) HasObservations(model string) bool {
	return qt.ObservationCount(model) > 0
}

// ClearModel removes all observations for a single model and returns the number removed.
func (qt *QualityTracker) ClearModel(model string) int {
	model = canonicalModelKey(model)
	if model == "" {
		return 0
	}
	qt.mu.Lock()
	defer qt.mu.Unlock()

	rb, ok := qt.models[model]
	if !ok {
		return 0
	}
	count := rb.count
	delete(qt.models, model)
	return count
}

// ClearAll removes all observations and returns the number removed.
func (qt *QualityTracker) ClearAll() int {
	qt.mu.Lock()
	defer qt.mu.Unlock()

	total := 0
	for _, rb := range qt.models {
		total += rb.count
	}
	qt.models = make(map[string]*ringBuffer)
	return total
}

// SeedFromHistory warms the tracker from recent inference observations in the database.
// Only stored quality scores are used here. The router should not infer
// efficacy from response length during warm start.
func (qt *QualityTracker) SeedFromHistory(ctx context.Context, store *db.Store) {
	if store == nil {
		return
	}

	rows, err := store.QueryContext(ctx,
		`SELECT provider, model, quality_score FROM inference_costs
		 WHERE model != '' AND quality_score IS NOT NULL
		 ORDER BY created_at DESC
		 LIMIT 500`)
	if err != nil {
		log.Warn().Err(err).Msg("quality tracker: failed to seed from history")
		return
	}
	defer func() { _ = rows.Close() }()

	seeded := 0
	for rows.Next() {
		var provider string
		var model string
		var quality float64
		if err := rows.Scan(&provider, &model, &quality); err != nil {
			continue
		}
		qt.Record(historyModelKey(provider, model), quality)
		seeded++
	}

	if seeded > 0 {
		log.Info().Int("seeded", seeded).Msg("quality tracker: warm-started from history")
	}
}

// IntentClassKey identifies a model+intentClass pair for quality tracking.
