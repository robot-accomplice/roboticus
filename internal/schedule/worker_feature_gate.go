package schedule

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// FeatureGate answers whether every required setting of a feature is set. The daemon wires
// configstate's implementation; schedule depends only on this interface.
type FeatureGate interface {
	FeatureReady(ctx context.Context, feature string) (missing []string, err error)
}

// FeatureBlockedError reports that a job did not run because its feature has unset required
// settings. Missing names every unset key so the operator knows what to supply.
type FeatureBlockedError struct {
	JobID   string
	Feature string
	Missing []string
}

func (e *FeatureBlockedError) Error() string {
	return fmt.Sprintf("job %s is blocked: feature %q needs these settings: %s",
		e.JobID, e.Feature, strings.Join(e.Missing, ", "))
}

// SetFeatureGate wires the gate that jobs with requires_feature are checked against.
func (w *CronWorker) SetFeatureGate(g FeatureGate) { w.gate = g }

// featureBlock returns nil when the job may run. A job with no requires_feature is never gated.
// A gated job FAILS CLOSED: with no gate wired, or a gate that errors, it does not run, because
// running it could execute work whose required settings are unset.
func (w *CronWorker) featureBlock(ctx context.Context, job *CronJob) error {
	if job.RequiresFeature == "" {
		return nil
	}
	if w.gate == nil {
		return &FeatureBlockedError{JobID: job.ID, Feature: job.RequiresFeature, Missing: []string{"(no feature gate wired)"}}
	}
	missing, err := w.gate.FeatureReady(ctx, job.RequiresFeature)
	if err != nil {
		return fmt.Errorf("job %s: feature %q readiness check failed: %w", job.ID, job.RequiresFeature, err)
	}
	if len(missing) > 0 {
		return &FeatureBlockedError{JobID: job.ID, Feature: job.RequiresFeature, Missing: missing}
	}
	return nil
}

// logFeatureBlock warns once per tick for a blocked job, naming the feature and every missing key.
func logFeatureBlock(job *CronJob, err error) {
	ev := log.Warn().Err(err).Str("job_id", job.ID).Str("job", job.Name).Str("feature", job.RequiresFeature)
	if fb, ok := err.(*FeatureBlockedError); ok {
		ev = ev.Strs("missing_settings", fb.Missing)
	}
	ev.Msg("cron worker: job not run, required settings are unset")
}
