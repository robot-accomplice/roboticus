package llm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

const (
	CostSourceInteractive = "interactive"
	CostSourceCron        = "cron"
	CostSourceSubagent    = "subagent"
	CostSourceAgency      = "agency"
	CostSourceBackground  = "background"
)

type costSourceKey struct{}

type costSourceInfo struct {
	source string
	jobID  string
}

// WithCostSource tags a context with the inference cost attribution source
// (interactive, cron, subagent) and optional job ID (KOP-320).
func WithCostSource(ctx context.Context, source, jobID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	source = normalizeCostSource(source)
	return context.WithValue(ctx, costSourceKey{}, costSourceInfo{
		source: source,
		jobID:  strings.TrimSpace(jobID),
	})
}

// CostSourceFromContext returns the normalized cost source and optional job ID.
func CostSourceFromContext(ctx context.Context) (source, jobID string) {
	if ctx != nil {
		if info, ok := ctx.Value(costSourceKey{}).(costSourceInfo); ok {
			return normalizeCostSource(info.source), info.jobID
		}
	}
	return CostSourceInteractive, ""
}

func normalizeCostSource(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case CostSourceCron:
		return CostSourceCron
	case CostSourceSubagent:
		return CostSourceSubagent
	case CostSourceAgency:
		return CostSourceAgency
	case CostSourceBackground:
		return CostSourceBackground
	default:
		return CostSourceInteractive
	}
}

func isBackgroundCostSource(source string) bool {
	return source == CostSourceCron || source == CostSourceSubagent || source == CostSourceAgency || source == CostSourceBackground
}

// dailyBackgroundSpend returns today's inference spend in USD attributed to
// background sources (cron and subagent). Fails closed on store read errors.
func (s *Service) dailyBackgroundSpend(ctx context.Context) (float64, error) {
	if s.store == nil {
		return 0, fmt.Errorf("llm: no store, cannot determine daily background inference spend")
	}
	today := time.Now().Format("2006-01-02")

	s.spend.mu.Lock()
	defer s.spend.mu.Unlock()
	if s.spend.bgDay == today && time.Since(s.spend.bgAt) < dailySpendTTL {
		return s.spend.bgTotal, s.spend.bgLoadErr
	}

	total, err := db.NewRouteQueries(s.store).DailyBackgroundInferenceSpend(ctx)
	if err != nil && ctx.Err() != nil {
		return 0, fmt.Errorf("llm: reading daily background inference spend: %w", err)
	}

	s.spend.bgDay, s.spend.bgAt, s.spend.bgLoadErr = today, time.Now(), err
	if err != nil {
		s.spend.bgTotal = 0
		return 0, fmt.Errorf("llm: reading daily background inference spend: %w", err)
	}
	s.spend.bgTotal = total
	return total, nil
}

func (s *Service) noteBackgroundSpend(source string, cost float64) {
	if cost <= 0 || !isBackgroundCostSource(source) {
		return
	}
	s.spend.mu.Lock()
	defer s.spend.mu.Unlock()
	s.spend.bgTotal += cost
}

func (s *Service) checkBackgroundShare(ctx context.Context, budget float64) error {
	bgShare := s.getBackgroundBudgetShare()
	if bgShare <= 0 || budget <= 0 {
		return nil
	}
	source, jobID := CostSourceFromContext(ctx)
	if !isBackgroundCostSource(source) {
		return nil
	}
	bgCap := budget * bgShare
	bgSpent, err := s.dailyBackgroundSpend(ctx)
	if err != nil {
		return err
	}
	if bgSpent >= bgCap {
		log.Warn().
			Str("source", source).
			Str("job_id", jobID).
			Float64("background_spent", bgSpent).
			Float64("background_cap", bgCap).
			Float64("daily_budget", budget).
			Msg("daily background inference budget share reached; refusing background call")
		return core.NewError(core.ErrPolicy, fmt.Sprintf(
			"daily background inference budget share reached (%s): spent $%.4f of $%.2f (%.0f%% of $%.2f daily ceiling); interactive turns remain available",
			source, bgSpent, bgCap, bgShare*100, budget))
	}
	return nil
}

func (s *Service) maybeWarnBudgetThreshold(spent, budget float64) {
	warnAt := s.getBudgetWarnAt()
	if warnAt <= 0 || budget <= 0 || spent < budget*warnAt {
		return
	}
	today := time.Now().Format("2006-01-02")
	s.spend.mu.Lock()
	if s.spend.warnedDay == today {
		s.spend.mu.Unlock()
		return
	}
	s.spend.warnedDay = today
	cb := s.onBudgetWarning
	s.spend.mu.Unlock()

	log.Warn().
		Float64("spent", spent).
		Float64("budget", budget).
		Float64("warn_at", warnAt).
		Msg("daily inference spend crossed warning threshold")
	if cb != nil {
		cb(spent, budget)
	}
}
