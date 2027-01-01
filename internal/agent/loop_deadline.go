// Code organization: part of package agent, split from loop.go (~500-line cap).
// Queue-aware service deadlines and interactive soft-deadline continue/abort prompts (KOP-214).
package agent

import (
	"context"
	"time"

	"roboticus/internal/llm"
)

const (
	defaultSoftDeadlineFraction = 0.75
	maxQueueWaitExtensionFactor = 2
	maxSoftExtensionFactor      = 2
)

// SoftDeadlineInfo describes the loop's liveness and timing when a soft
// deadline is reached on an interactive turn.
type SoftDeadlineInfo struct {
	ServiceElapsed time.Duration
	QueueWaited    time.Duration
	Limit          time.Duration
	LivenessState  string
	Activity       string
}

// SoftDeadlineDecision is the interactive user's response to a soft-deadline
// prompt. Continue=false (including prompt timeout) defaults to clean abort.
type SoftDeadlineDecision struct {
	Continue  bool
	Extension time.Duration
}

// SoftDeadlinePromptFunc prompts an interactive user to keep waiting or abort.
// It runs between loop steps when no provider concurrency slot is held.
type SoftDeadlinePromptFunc func(ctx context.Context, info SoftDeadlineInfo) SoftDeadlineDecision

// LongTurnPolicy configures soft-deadline prompting for interactive turns.
// Non-interactive turns (Interactive=false) always use the hard deadline only.
type LongTurnPolicy struct {
	Interactive          bool
	SoftDeadlineFraction float64
	SoftDeadlinePrompt   SoftDeadlinePromptFunc
}

type loopDeadline struct {
	start        time.Time
	baseDuration time.Duration
	extraGrant   time.Duration
	policy       LongTurnPolicy
	queueTracker *llm.QueueWaitTracker
	softPrompted bool
}

func (l *Loop) newLoopDeadline(ctx context.Context, loopDuration time.Duration) (context.Context, *loopDeadline) {
	ctx, tracker := llm.WithQueueWaitTracker(ctx)
	return ctx, &loopDeadline{
		start:        time.Now(),
		baseDuration: loopDuration,
		policy:       l.config.LongTurn,
		queueTracker: tracker,
	}
}

func (d *loopDeadline) effectiveQueueCredit() time.Duration {
	if d.baseDuration <= 0 || d.queueTracker == nil {
		return 0
	}
	waited := d.queueTracker.TotalWait()
	maxCredit := d.baseDuration * maxQueueWaitExtensionFactor
	if waited > maxCredit {
		return maxCredit
	}
	return waited
}

func (d *loopDeadline) serviceElapsed(now time.Time) time.Duration {
	elapsed := now.Sub(d.start) - d.effectiveQueueCredit()
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

// check evaluates the queue-aware service deadline and, for interactive turns
// with a prompt handler, triggers the soft-deadline continue/abort prompt once.
// Returns (true, limit) when the turn must finalize on deadline.
func (d *loopDeadline) check(ctx context.Context) (bool, time.Duration) {
	limit := d.baseDuration + d.extraGrant
	if d.baseDuration <= 0 {
		return true, d.baseDuration
	}
	now := time.Now()
	serviceElapsed := d.serviceElapsed(now)

	// Interactive soft-deadline prompt: fires once when service time crosses the
	// soft threshold (before the hard ceiling) while no provider slot is held.
	if d.policy.Interactive && d.policy.SoftDeadlinePrompt != nil && !d.softPrompted {
		frac := d.policy.SoftDeadlineFraction
		if frac <= 0 || frac >= 1 {
			frac = defaultSoftDeadlineFraction
		}
		softAt := time.Duration(float64(d.baseDuration) * frac)
		if serviceElapsed >= softAt && serviceElapsed < limit {
			d.softPrompted = true
			liveness := "live"
			activity := "working through turn steps"
			if queued, _, _ := d.queueTracker.Snapshot(); queued {
				liveness = "queued"
				activity = "waiting in local model queue"
			}
			decision := d.policy.SoftDeadlinePrompt(ctx, SoftDeadlineInfo{
				ServiceElapsed: serviceElapsed,
				QueueWaited:    d.queueTracker.TotalWait(),
				Limit:          limit,
				LivenessState:  liveness,
				Activity:       activity,
			})
			if !decision.Continue {
				return true, limit
			}
			ext := decision.Extension
			if ext <= 0 {
				ext = d.baseDuration / 2
			}
			maxGrant := d.baseDuration * maxSoftExtensionFactor
			if d.extraGrant+ext > maxGrant {
				ext = maxGrant - d.extraGrant
			}
			if ext > 0 {
				d.extraGrant += ext
			}
			limit = d.baseDuration + d.extraGrant
			serviceElapsed = d.serviceElapsed(time.Now())
		}
	}

	if serviceElapsed >= limit {
		return true, limit
	}
	return false, limit
}
