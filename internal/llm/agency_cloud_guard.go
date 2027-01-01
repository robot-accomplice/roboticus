package llm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// ErrAgencyCloudBudgetExceeded is returned when an autonomous agency turn is
// refused a paid cloud route because agency cloud spend is disabled (0) or has
// reached its configured per-window token or USD cap (KOP-50).
var ErrAgencyCloudBudgetExceeded = errors.New("agency cloud budget exceeded")

type localOnlyKey struct{}

// WithLocalOnly marks a context so llm.Service refuses any non-local (cloud)
// provider candidate in the routing/fallback chain. Local routes still run.
func WithLocalOnly(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, localOnlyKey{}, true)
}

// LocalOnlyFromCtx reports whether the context forbids cloud fallback routes.
func LocalOnlyFromCtx(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(localOnlyKey{}).(bool)
	return v
}

// AgencyCloudBudget configures the autonomous agency paid-cloud spend guard.
// When both TokenLimit and CostLimitUSD are 0, agency turns are local-only and
// cannot fall back to paid cloud providers.
type AgencyCloudBudget struct {
	TokenLimit   int
	CostLimitUSD float64
	WindowHours  int
}

// AgencyCloudBudgetFromConfig projects AgencyConfig into an AgencyCloudBudget.
func AgencyCloudBudgetFromConfig(cfg core.AgencyConfig) AgencyCloudBudget {
	return AgencyCloudBudget{
		TokenLimit:   cfg.CloudTokenDailyLimit,
		CostLimitUSD: cfg.CloudCostDailyLimit,
		WindowHours:  cfg.CloudBudgetWindowHours,
	}
}

func effectiveAgencyWindowHours(hours int) int {
	if hours <= 0 {
		return core.DefaultAgencyCloudBudgetWindowHours
	}
	return hours
}

type agencyCloudGuardState struct {
	mu          sync.Mutex
	budget      AgencyCloudBudget
	onExceeded  func(reason string)
	hasMemo     bool
	memoAt      time.Time
	memoWindow  int
	memoTokens  int64
	memoCostUSD float64
	memoErr     error
}

// SetAgencyCloudBudget updates the live agency cloud spend limits without restarting.
func (s *Service) SetAgencyCloudBudget(b AgencyCloudBudget) {
	if s == nil {
		return
	}
	s.agencyCloud.mu.Lock()
	s.agencyCloud.budget = b
	s.agencyCloud.hasMemo = false
	s.agencyCloud.mu.Unlock()
}

// SetOnAgencyCloudBudgetExceeded registers the callback invoked when an agency
// cloud cap is crossed (used by the daemon to auto-pause the agency loop).
func (s *Service) SetOnAgencyCloudBudgetExceeded(fn func(reason string)) {
	if s == nil {
		return
	}
	s.agencyCloud.mu.Lock()
	s.agencyCloud.onExceeded = fn
	s.agencyCloud.mu.Unlock()
}

func (s *Service) agencyCloudWindowSpend(ctx context.Context, windowHours int) (int64, float64, error) {
	if s.store == nil {
		return 0, 0, errors.New("llm: no store, cannot determine agency cloud spend")
	}

	s.agencyCloud.mu.Lock()
	if s.agencyCloud.hasMemo && s.agencyCloud.memoWindow == windowHours && time.Since(s.agencyCloud.memoAt) < dailySpendTTL {
		tokens, cost, loadErr := s.agencyCloud.memoTokens, s.agencyCloud.memoCostUSD, s.agencyCloud.memoErr
		s.agencyCloud.mu.Unlock()
		return tokens, cost, loadErr
	}
	s.agencyCloud.mu.Unlock()

	tokens, cost, err := db.NewRouteQueries(s.store).AgencyCloudSpendSince(ctx, windowHours)
	if err != nil && ctx.Err() != nil {
		return 0, 0, fmt.Errorf("llm: reading agency cloud spend: %w", err)
	}

	s.agencyCloud.mu.Lock()
	s.agencyCloud.hasMemo = true
	s.agencyCloud.memoAt = time.Now()
	s.agencyCloud.memoWindow = windowHours
	s.agencyCloud.memoErr = err
	if err != nil {
		s.agencyCloud.memoTokens = 0
		s.agencyCloud.memoCostUSD = 0
		s.agencyCloud.mu.Unlock()
		return 0, 0, fmt.Errorf("llm: reading agency cloud spend: %w", err)
	}
	s.agencyCloud.memoTokens = tokens
	s.agencyCloud.memoCostUSD = cost
	s.agencyCloud.mu.Unlock()
	return tokens, cost, nil
}

func agencyBudgetBreachReason(b AgencyCloudBudget, tokens int64, costUSD float64) string {
	windowH := effectiveAgencyWindowHours(b.WindowHours)
	if b.TokenLimit > 0 && tokens >= int64(b.TokenLimit) {
		return fmt.Sprintf("agency cloud token cap reached: used %d of %d tokens in the last %dh", tokens, b.TokenLimit, windowH)
	}
	if b.CostLimitUSD > 0 && costUSD >= b.CostLimitUSD {
		return fmt.Sprintf("agency cloud spend cap reached: spent $%.4f of $%.2f in the last %dh", costUSD, b.CostLimitUSD, windowH)
	}
	return ""
}

func (s *Service) notifyAgencyBudgetExceeded(reason string) {
	s.agencyCloud.mu.Lock()
	cb := s.agencyCloud.onExceeded
	s.agencyCloud.mu.Unlock()
	if cb != nil {
		cb(reason)
	}
}

// checkAgencyCloudAllowed enforces the autonomous agency paid-cloud guard per
// candidate provider. Local providers are always allowed; cloud providers are
// refused when LocalOnly is set, when both caps are 0, or when the window cap
// has been reached (which also triggers the auto-pause callback).
func (s *Service) checkAgencyCloudAllowed(ctx context.Context, p *Provider, pm providerModel) error {
	if p != nil && p.IsLocal {
		return nil
	}
	if LocalOnlyFromCtx(ctx) {
		log.Warn().
			Str("provider", pm.provider).
			Str("model", pm.model).
			Msg("refusing agency cloud fallback: local-only mode")
		return fmt.Errorf("%w: %w: cloud provider %q refused (agency local-only mode; raise agency.cloud_token_daily_limit or agency.cloud_cost_daily_limit to allow cloud fallback)",
			core.ErrPolicy, ErrAgencyCloudBudgetExceeded, pm.provider)
	}
	source, _ := CostSourceFromContext(ctx)
	if source != CostSourceAgency {
		return nil
	}

	s.agencyCloud.mu.Lock()
	budget := s.agencyCloud.budget
	s.agencyCloud.mu.Unlock()

	if budget.TokenLimit <= 0 && budget.CostLimitUSD <= 0 {
		log.Warn().
			Str("provider", pm.provider).
			Str("model", pm.model).
			Msg("refusing agency cloud call: cloud token and cost limits are both 0")
		return fmt.Errorf("%w: %w: cloud provider %q refused because agency cloud spend is disabled (cloud_token_daily_limit=0, cloud_cost_daily_limit=0)",
			core.ErrPolicy, ErrAgencyCloudBudgetExceeded, pm.provider)
	}

	windowH := effectiveAgencyWindowHours(budget.WindowHours)
	tokens, costUSD, err := s.agencyCloudWindowSpend(ctx, windowH)
	if err != nil {
		log.Warn().Err(err).Str("provider", pm.provider).Msg("refusing agency cloud call: cannot read agency cloud spend (fail-closed)")
		return fmt.Errorf("%w: %w: %v", core.ErrPolicy, ErrAgencyCloudBudgetExceeded, err)
	}
	if reason := agencyBudgetBreachReason(budget, tokens, costUSD); reason != "" {
		log.Warn().
			Str("provider", pm.provider).
			Str("model", pm.model).
			Int64("tokens", tokens).
			Int("token_limit", budget.TokenLimit).
			Float64("cost_usd", costUSD).
			Float64("cost_limit_usd", budget.CostLimitUSD).
			Int("window_hours", windowH).
			Msg("agency cloud budget reached; refusing cloud route and auto-pausing agency")
		s.notifyAgencyBudgetExceeded(reason)
		return fmt.Errorf("%w: %w: %s", core.ErrPolicy, ErrAgencyCloudBudgetExceeded, reason)
	}
	return nil
}

// noteAgencyCloudSpend folds a completed agency cloud call into the in-memory
// window memo and fires the auto-pause callback immediately if that call pushed
// usage over a configured positive cap.
func (s *Service) noteAgencyCloudSpend(source string, isLocal bool, tokens int64, cost float64) {
	if source != CostSourceAgency || isLocal || (tokens <= 0 && cost <= 0) {
		return
	}
	s.agencyCloud.mu.Lock()
	if s.agencyCloud.hasMemo {
		s.agencyCloud.memoTokens += tokens
		s.agencyCloud.memoCostUSD += cost
	}
	budget := s.agencyCloud.budget
	curTokens := s.agencyCloud.memoTokens
	curCost := s.agencyCloud.memoCostUSD
	hasMemo := s.agencyCloud.hasMemo
	cb := s.agencyCloud.onExceeded
	s.agencyCloud.mu.Unlock()

	if !hasMemo {
		return
	}
	if reason := agencyBudgetBreachReason(budget, curTokens, curCost); reason != "" && cb != nil {
		log.Warn().
			Int64("tokens", curTokens).
			Int("token_limit", budget.TokenLimit).
			Float64("cost_usd", curCost).
			Float64("cost_limit_usd", budget.CostLimitUSD).
			Msg("agency cloud call crossed budget cap; auto-pausing agency")
		cb(reason)
	}
}
