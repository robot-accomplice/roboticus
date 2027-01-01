// Code organization: part of package llm, split from service_complete.go (~500-line cap). The
// daily inference spend ceiling: a run that exhausts the configured budget ASKS the operator what
// to do rather than silently spending past it or silently stopping.
package llm

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// SpendAuthorizer decides what happens when daily inference spend reaches the configured budget.
// It is the Service's only channel back to whoever is driving the run.
//
// NIL MEANS UNATTENDED, and that is the whole point of the interface. An API session, a cron
// trigger or a benchmark has nobody to ask, so the ceiling is enforced immediately rather than
// blocking a run on a decision that will never be made. This mirrors agent.UserInformer, which
// makes the same distinction for the ReAct turn ceiling.
type SpendAuthorizer interface {
	// AuthorizeOverspend reports whether the run may continue past the budget. Implementations
	// are expected to put the decision to the operator IN THE INSTANCE and block on the answer;
	// returning false stops the turn.
	AuthorizeOverspend(ctx context.Context, spent, budget float64) bool
}

// spendAuthorizerKey carries a per-run authorizer on the context.
type spendAuthorizerKey struct{}

// WithSpendAuthorizer attaches the decision channel for THIS run.
//
// The authorizer has to be per-run rather than per-Service: one process serves many runs, and the
// channel back to "whoever is driving" is a property of the run, not of the inference service. An
// attended chat turn can ask its operator; a cron trigger sharing the same Service cannot. Passing
// nil leaves the context unchanged, so an unattended caller simply never installs one and the
// ceiling is enforced without asking. Same shape as WithInferenceObserver.
func WithSpendAuthorizer(ctx context.Context, auth SpendAuthorizer) context.Context {
	if auth == nil {
		return ctx
	}
	return context.WithValue(ctx, spendAuthorizerKey{}, auth)
}

func spendAuthorizerFromContext(ctx context.Context) SpendAuthorizer {
	if ctx == nil {
		return nil
	}
	auth, _ := ctx.Value(spendAuthorizerKey{}).(SpendAuthorizer)
	return auth
}

// spendCeilingError is the terminal error for an enforced ceiling. It names the figures so an
// operator reading a failed turn can tell a budget stop from a provider outage without digging.
func spendCeilingError(spent, budget float64) error {
	return core.NewError(core.ErrPolicy, fmt.Sprintf(
		"daily inference budget reached: spent $%.4f of $%.2f. Raise daily_inference_budget, "+
			"or approve the overspend when asked", spent, budget))
}

// dailySpendTTL bounds how stale the spend figure may be. state.db is always contended, so a SUM
// on every single inference is a lock this path does not need to take: within one TTL the figure
// can only undercount by the spend of that window, and the ceiling is re-checked on the next call.
//
// It is NOT a magic number chosen for feel -- it is the largest window in which the undercount
// stays smaller than a single expensive turn, which is the granularity the ceiling can enforce at
// all. A budget cannot be enforced more finely than the cost of the call that crosses it.
const dailySpendTTL = 30 * time.Second

// spendMemo caches the daily total behind its TTL.
type spendMemo struct {
	mu        sync.Mutex
	total     float64
	at        time.Time
	day       string
	loadErr   error
	bgTotal   float64
	bgAt      time.Time
	bgDay     string
	bgLoadErr error
	warnedDay string
}

// dailySpend returns today's total inference cost in USD.
//
// A read failure is NOT treated as zero spend. Returning 0 on a broken store would silently
// convert "I cannot tell what has been spent" into "nothing has been spent", which is the exact
// shape of a fail-open money guard: the one condition under which the ceiling must hold hardest is
// the one where it would disappear. The error propagates and the caller refuses the turn.
func (s *Service) dailySpend(ctx context.Context) (float64, error) {
	if s.store == nil {
		return 0, fmt.Errorf("llm: no store, cannot determine daily inference spend")
	}
	// Day boundary in the store's own clock, so the memo cannot serve yesterday's total across
	// midnight and hand the run a full fresh budget an hour early (or late).
	today := time.Now().Format("2006-01-02")

	s.spend.mu.Lock()
	defer s.spend.mu.Unlock()
	if s.spend.day == today && time.Since(s.spend.at) < dailySpendTTL {
		return s.spend.total, s.spend.loadErr
	}

	var total float64
	err := s.store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(cost), 0) FROM inference_costs WHERE date(created_at) = date('now')`,
	).Scan(&total)

	// A failure that belongs to the CALLER's context is not a fact about the store, so it must not
	// enter the shared memo. The memo serves every caller in the process for dailySpendTTL: caching
	// one caller's cancellation makes the next 30s of unrelated inference fail at the budget gate,
	// before any attempt is recorded. Observed on loyd 2026-11-20 — a judge call with an expired
	// context failed here, and the next turn's think call died in 149ms with inference_attempts=0
	// and a context-deadline error it never owned. Report it to this caller and leave the memo
	// untouched so the next read goes to the store.
	if err != nil && ctx.Err() != nil {
		return 0, fmt.Errorf("llm: reading daily inference spend: %w", err)
	}

	s.spend.day, s.spend.at, s.spend.loadErr = today, time.Now(), err
	if err != nil {
		s.spend.total = 0
		return 0, fmt.Errorf("llm: reading daily inference spend: %w", err)
	}
	s.spend.total = total
	return total, nil
}

// noteSpend folds a just-recorded cost into the memo so spend inside one TTL window is not
// invisible to the ceiling. Without it a burst of expensive calls within 30s would all see the
// same pre-burst total and every one of them would pass a budget the first had already exhausted.
func (s *Service) noteSpend(cost float64) {
	if cost <= 0 {
		return
	}
	s.spend.mu.Lock()
	defer s.spend.mu.Unlock()
	s.spend.total += cost
}

// refuseUnmeasurableSpend stops an UNATTENDED run from spending on a provider whose cost cannot
// be counted against the configured ceiling.
//
// dailySpend already refuses to turn "I cannot tell what has been spent" into "nothing has been
// spent" when the store read fails. A provider with no configured rate is the same failure
// arriving by the other road: the read succeeds, the sum is honest, and it is 0.00 because the
// only term feeding it (Usage.Cost) multiplies tokens by a rate nobody set. The ceiling then
// never fires, and the money is spent anyway -- the exact fail-open shape this file exists to
// prevent.
//
// It binds only when a ceiling is actually configured: with no budget there is nothing to
// enforce and no reason to refuse a route. And it binds only on the unattended path, matching
// SpendAuthorizer's existing meaning -- an operator who is present can see the spend and decide
// for themselves, while an API session, cron trigger or benchmark has nobody to ask and must not
// quietly run up a bill the books will record as zero.
//
// The remedy is in the message on purpose: the fix is a rate in the provider config, or an
// explicit UnmeteredReason when per-token billing genuinely does not apply.
func (s *Service) refuseUnmeasurableSpend(ctx context.Context, p *Provider, pm providerModel) error {
	dailyBudget := s.getDailyInferenceBudget()
	if dailyBudget <= 0 || p.SpendMeasurable() {
		return nil
	}
	if auth := spendAuthorizerFromContext(ctx); auth != nil || s.spendAuth != nil {
		return nil // attended: the operator can see what this costs and decide
	}
	log.Warn().
		Str("provider", pm.provider).
		Str("model", pm.model).
		Float64("daily_budget", dailyBudget).
		Msg("refusing unattended inference: provider has no configured per-token rate, so its spend cannot be counted against the daily ceiling")
	return core.NewError(core.ErrLLM, fmt.Sprintf(
		"provider %q has no configured per-token rate, so spend against the $%.2f daily ceiling cannot be measured; "+
			"unattended runs refuse it rather than spend unaccounted. Set cost_per_input_token/cost_per_output_token "+
			"for this provider, or unmetered_reason if it does not bill per token",
		pm.provider, dailyBudget))
}

// checkInferenceBudget enforces the daily spend ceiling for one inference, returning a non-nil
// error when the turn must not proceed.
//
// Sited at the Service rather than in the agent loop deliberately: the loop is one of several
// callers (the pipeline, background work and benchmarks all reach inference too), and a spend
// guard installed at one caller of a sink that has many is the recurring defect this project's
// premortems keep finding. Every paid call in the process passes through here.
func (s *Service) checkInferenceBudget(ctx context.Context, budget float64) error {
	if budget <= 0 { // 0 = unset/auto: no ceiling configured, nothing to enforce
		return nil
	}
	spent, err := s.dailySpend(ctx)
	if err != nil {
		return err
	}
	s.maybeWarnBudgetThreshold(spent, budget)
	if err := s.checkBackgroundShare(ctx, budget); err != nil {
		return err
	}
	if spent < budget {
		return nil
	}

	// The run's own authorizer wins over the service default: the Service outlives any one run.
	auth := spendAuthorizerFromContext(ctx)
	if auth == nil {
		auth = s.spendAuth
	}
	if auth == nil {
		log.Warn().Float64("spent", spent).Float64("budget", budget).
			Msg("daily inference budget reached on an unattended run; refusing the turn")
		return spendCeilingError(spent, budget)
	}
	if auth.AuthorizeOverspend(ctx, spent, budget) {
		log.Info().Float64("spent", spent).Float64("budget", budget).
			Msg("operator authorized inference spend past the daily budget")
		return nil
	}
	return spendCeilingError(spent, budget)
}
