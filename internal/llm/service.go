package llm

import (
	"context"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
)

// Service is the top-level LLM orchestrator. It composes caching, routing,
// circuit breaking, dedup, and multi-provider failover into a single
// Complete/Stream interface.
//
// Request flow:
//
//	Request → Dedup → Cache check → Router (model selection) →
//	Circuit breaker → Client (format translation + HTTP) →
//	Cache store → Response
type Service struct {
	cfgMu     sync.RWMutex
	providers map[string]*Client
	// priority makes background inference on a local route yield to the user's turn.
	priority          turnPriority
	router            *Router
	breakers          *BreakerRegistry
	dedup             *Dedup
	transforms        *TransformPipeline
	primary           string   // primary model name
	fallbacks         []string // fallback model names
	store             *db.Store
	bgWorker          *core.BackgroundWorker
	Confidence        *ConfidenceEvaluator
	Escalation        *EscalationTracker
	SessionEscalation *SessionEscalationTracker
	quality           *QualityTracker
	intentQuality     *IntentQualityTracker
	latency           *LatencyTracker
	errBus            *errbus.ErrorBus
	toolBlocklist     []string // models that don't support tools (config override)
	toolAllowlist     []string // force tool support (config override)
	multimodal        core.MultimodalConfig
	// bundledChatCtxSize is the resolved --ctx-size of the bundled chat sidecar, or 0 when it is
	// unknown. It is the MEASURED window for every route served by that host, and the dispatch
	// guard refuses an oversized request against it (see guardContextCapacity).
	bundledChatCtxSize int
	// servedWindows caches the context window each LOCAL provider's server reports (served_context_window.go).
	servedWindows servedWindowCache
	// Daily inference spend ceiling. 0 = unset/auto, i.e. no ceiling. spend memoizes
	// today's total; spendAuth is nil on an unattended run, which enforces immediately.
	dailyInferenceBudget  float64
	backgroundBudgetShare float64
	budgetWarnAt          float64
	onBudgetWarning       func(spent, budget float64)
	spend                 spendMemo
	agencyCloud           agencyCloudGuardState
	spendAuth             SpendAuthorizer
	visionMemo            *visionEvidenceMemo
	fundingMu             sync.Mutex                         // serializes durable funding-state read-modify-write
	fundingObserver       func(provider string, paused bool) // notified on credit-exhaustion transitions (daemon delivers the user journey)
	chatHostBackend       atomic.Value                       // string: active bundled chat-host offload backend ("vulkan-gpu"|"metal"|"cpu"), published by the daemon when the sidecar serves
	declaredRoute         atomic.Pointer[DeclaredRoute]      // operator route declaration (PM-R74), enforced on every request
	shadowController      controllerCompleter                // optional auxiliary controller sidecar for shadow escalation (KOP-59), guarded by cfgMu
	shadowControllerModel string
}

// ApplyHotConfig live-updates primary model, fallback chain, and daily
// inference budget ceilings without restarting the daemon (KOP-84).
func (s *Service) ApplyHotConfig(primary string, fallbacks []string, dailyBudget, bgShare, warnAt float64) {
	if s == nil {
		return
	}
	fbCopy := append([]string(nil), fallbacks...)
	s.cfgMu.Lock()
	s.primary = primary
	s.fallbacks = fbCopy
	s.dailyInferenceBudget = dailyBudget
	s.backgroundBudgetShare = bgShare
	s.budgetWarnAt = warnAt
	s.cfgMu.Unlock()
}

// SetShadowController binds or clears the optional auxiliary controller client
// used for shadow-mode escalation evaluation (KOP-59). Passing nil disables
// shadow evaluation.
func (s *Service) SetShadowController(client controllerCompleter, model string) {
	if s == nil {
		return
	}
	s.cfgMu.Lock()
	s.shadowController = client
	s.shadowControllerModel = strings.TrimSpace(model)
	s.cfgMu.Unlock()
}

func (s *Service) shadowControllerSnapshot() (controllerCompleter, string) {
	if s == nil {
		return nil, ""
	}
	s.cfgMu.RLock()
	ctrl, model := s.shadowController, s.shadowControllerModel
	s.cfgMu.RUnlock()
	return ctrl, model
}

func (s *Service) getDailyInferenceBudget() float64 {
	s.cfgMu.RLock()
	v := s.dailyInferenceBudget
	s.cfgMu.RUnlock()
	return v
}

func (s *Service) getBackgroundBudgetShare() float64 {
	s.cfgMu.RLock()
	v := s.backgroundBudgetShare
	s.cfgMu.RUnlock()
	return v
}

func (s *Service) getBudgetWarnAt() float64 {
	s.cfgMu.RLock()
	v := s.budgetWarnAt
	s.cfgMu.RUnlock()
	return v
}

// ServiceConfig holds configuration for the LLM service.
type ServiceConfig struct {
	Providers []Provider
	// KeyResolver resolves API keys for THIS service's providers. When set it is stamped onto each
	// provider at construction, so the service authenticates through its own keystore rather than a
	// process-wide one -- which is what makes two services with different keystores expressible in
	// one process (KOP-120 (#354)). Nil leaves each provider on the process-scoped fallback.
	KeyResolver     KeyResolverFunc
	Primary         string
	Fallbacks       []string
	Policies        map[string]ModelPolicy
	RoleEligibility map[string]RoleEligibility
	Breaker         CircuitBreakerConfig
	Router          RouterConfig
	ConfidenceFloor float64                // minimum confidence to accept local response (0 = use default)
	BGWorker        *core.BackgroundWorker // shared worker pool for async tasks
	ErrBus          *errbus.ErrorBus       // centralized error reporting
	ToolBlocklist   []string               // models that don't support tools (config override)
	ToolAllowlist   []string               // force tool support (config override)
	Multimodal      core.MultimodalConfig  // runtime-owned media preprocessing settings
	// DailyInferenceBudget is the daily LLM spend ceiling in USD (0 = unset, no ceiling).
	DailyInferenceBudget float64
	// BackgroundBudgetShare is the fraction (0..1) of DailyInferenceBudget allowed for
	// background sources (cron, subagent). 0 disables the background split (KOP-320).
	BackgroundBudgetShare float64
	// BudgetWarnAt is the fraction (0..1) of DailyInferenceBudget at which one operator
	// warning fires per calendar day. 0 disables warnings (KOP-320).
	BudgetWarnAt float64
	// OnBudgetWarning is invoked once per calendar day when spend crosses BudgetWarnAt.
	OnBudgetWarning func(spent, budget float64)
	// AgencyCloudBudget caps autonomous agency paid-cloud spend per window (KOP-50).
	AgencyCloudBudget AgencyCloudBudget
	// OnAgencyCloudBudgetExceeded is invoked when an agency cloud cap is crossed.
	OnAgencyCloudBudgetExceeded func(reason string)
	// BundledChatCtxSize is the resolved --ctx-size of the bundled chat sidecar (0 = unknown).
	// With 0 the dispatch guard falls back to the static model table.
	BundledChatCtxSize int
	// SpendAuthorizer is asked what to do when the budget is reached. Nil = unattended:
	// the ceiling is enforced without asking, because there is nobody to ask.
	SpendAuthorizer SpendAuthorizer
	// BackgroundIdleDeferSeconds defers background callers on local providers for this
	// many seconds after an interactive turn completes (0 disables deferral).
	BackgroundIdleDeferSeconds int
}

// RoleEligibility controls whether a model is eligible for orchestrator and/or
// subagent routing.
type RoleEligibility struct {
	Orchestrator bool   `json:"orchestrator"`
	Subagent     bool   `json:"subagent"`
	Reason       string `json:"reason,omitempty"`
}

type providerModel struct {
	provider string
	model    string
}

// NewService creates the LLM orchestrator.
func NewService(cfg ServiceConfig, store *db.Store) (*Service, error) {
	clients := make(map[string]*Client)
	var targets []RouteTarget

	// Build the ordered routing target list directly from primary + fallbacks.
	// We intentionally keep multiple models per provider so the router can make
	// per-model local-vs-cloud choices instead of collapsing an entire provider
	// onto its first configured model.
	targetSpecs := orderedRoutingSpecs(cfg.Primary, cfg.Fallbacks)

	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		// Stamp the service's resolver onto the provider before any client is built. A provider that
		// already carries one keeps it: a caller who set a resolver on a specific provider meant it,
		// and a service-wide default must not overwrite a deliberate per-provider choice.
		if cfg.KeyResolver != nil && p.resolveKey == nil {
			p.resolveKey = cfg.KeyResolver
		}
		client, err := NewClient(p)
		if err != nil {
			log.Warn().Err(err).Str("provider", p.Name).Msg("skipping provider")
			continue
		}
		clients[p.Name] = client

		// Only add routing targets for explicitly ordered primary/fallback specs.
		// Providers not named in that ordered list are never routing candidates,
		// though they may still be reached via explicit "provider/model" requests.
		for _, target := range targetSpecs[p.Name] {
			orchestratorEligible, subagentEligible, eligibilityReason := inferRouteTargetEligibility(target, cfg.RoleEligibility)
			policy := effectiveModelPolicy(target, cfg.Policies)
			targets = append(targets, RouteTarget{
				Model:                target,
				Provider:             p.Name,
				Tier:                 resolveRouteTargetTier(target, policy),
				IsLocal:              p.IsLocal,
				Cost:                 routeTargetCost(p),
				State:                policy.State,
				PrimaryReasonCode:    policy.PrimaryReasonCode,
				ReasonCodes:          append([]string(nil), policy.ReasonCodes...),
				HumanReason:          policy.HumanReason,
				EvidenceRefs:         append([]string(nil), policy.EvidenceRefs...),
				PolicySource:         policy.Source,
				OrchestratorEligible: orchestratorEligible,
				SubagentEligible:     subagentEligible,
				EligibilityReason:    eligibilityReason,
			})
		}
	}

	if len(clients) == 0 {
		log.Warn().Msg("no LLM providers configured; inference will fail until a provider is added")
	}

	floor := 0.7
	if cfg.ConfidenceFloor > 0 {
		floor = cfg.ConfidenceFloor
	}

	bgw := cfg.BGWorker
	if bgw == nil {
		bgw = core.NewBackgroundWorker(16)
	}

	svc := &Service{
		providers: clients,
		priority: turnPriority{
			idleCooldown: time.Duration(max(cfg.BackgroundIdleDeferSeconds, 0)) * time.Second,
		},
		router:                NewRouter(targets, cfg.Router),
		breakers:              NewBreakerRegistry(cfg.Breaker),
		dedup:                 NewDedup(),
		transforms:            DefaultTransformPipeline(),
		primary:               cfg.Primary,
		fallbacks:             cfg.Fallbacks,
		store:                 store,
		dailyInferenceBudget:  cfg.DailyInferenceBudget,
		backgroundBudgetShare: cfg.BackgroundBudgetShare,
		budgetWarnAt:          cfg.BudgetWarnAt,
		onBudgetWarning:       cfg.OnBudgetWarning,
		agencyCloud: agencyCloudGuardState{
			budget:     cfg.AgencyCloudBudget,
			onExceeded: cfg.OnAgencyCloudBudgetExceeded,
		},
		bundledChatCtxSize: cfg.BundledChatCtxSize,
		spendAuth:          cfg.SpendAuthorizer,
		bgWorker:           bgw,
		Confidence:         NewConfidenceEvaluator(floor),
		Escalation:         NewEscalationTracker(),
		SessionEscalation:  NewSessionEscalationTracker(cfg.Fallbacks),
		quality:            NewQualityTracker(100),
		intentQuality:      NewIntentQualityTracker(100),
		latency:            NewLatencyTracker(100),
		errBus:             cfg.ErrBus,
		toolBlocklist:      cfg.ToolBlocklist,
		toolAllowlist:      cfg.ToolAllowlist,
		multimodal:         cfg.Multimodal,
		visionMemo:         newVisionEvidenceMemo(),
	}
	svc.router.SetToolSupportPolicy(cfg.ToolAllowlist, cfg.ToolBlocklist)

	// Metascore routing is always enabled when the service has quality/latency
	// tracking (which it always does). This ensures every code path that creates
	// a Service — daemon, API server, tests — gets metascore routing without
	// requiring explicit wiring at each call site.
	svc.router.SetIntentQualityTracker(svc.intentQuality)
	svc.router.EnableMetascoreRouting(svc.quality, svc.latency, nil, svc.breakers)

	// Load persisted routing weights so spider-graph settings survive restarts.
	if store != nil {
		svc.loadPersistedRoutingWeights(store)
		// Restore durable funding state so routing keeps avoiding credit-exhausted
		// providers across restarts instead of re-discovering them one wasted call
		// at a time.
		svc.restoreFundingState()
	}

	return svc, nil
}

// unmeasurableRouteCost is the cost-aware ranking value for a provider whose spend cannot be
// measured. It is deliberately the largest representable cost rather than zero: cost-aware
// selection picks the SMALLEST Cost, so an unpriced paid provider left at 0.0 does not merely
// escape the spend ceiling, it OUTRANKS every correctly-priced provider and attracts the traffic
// whose cost is invisible. Ranking it last means an unmeasurable route is a deliberate last
// resort, never the default the router drifts toward.
const unmeasurableRouteCost = math.MaxFloat64

// routeTargetCost is the cost the router ranks this provider by. See unmeasurableRouteCost.
// Measurability is asked of Provider.SpendMeasurable rather than re-derived here, so the router
// and the spend ceiling can never disagree about which providers are accountable.
func routeTargetCost(p *Provider) float64 {
	if p.SpendMeasurable() {
		return p.CostPerOutputTok
	}
	return unmeasurableRouteCost
}

func orderedRoutingSpecs(primary string, fallbacks []string) map[string][]string {
	specs := make(map[string][]string)
	seen := make(map[string]struct{})

	add := func(spec string) {
		provider, model := splitModelSpec(spec)
		if provider == "" || model == "" {
			return
		}
		key := provider + "/" + model
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		specs[provider] = append(specs[provider], model)
	}

	add(primary)
	for _, fb := range fallbacks {
		add(fb)
	}
	return specs
}

func inferRouteTargetEligibility(model string, overrides map[string]RoleEligibility) (bool, bool, string) {
	if eligibility, ok := lookupRoleEligibilityOverride(overrides, model); ok {
		return eligibility.Orchestrator, eligibility.Subagent, strings.TrimSpace(eligibility.Reason)
	}
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case lower == "":
		return true, true, "unspecified_default"
	case strings.Contains(lower, "coder") || strings.Contains(lower, "codestral") || strings.Contains(lower, "codegeex"):
		return false, true, "coding_specialist_subagent_only"
	case strings.Contains(lower, "embed") || strings.Contains(lower, "embedding") || strings.Contains(lower, "rerank") || strings.Contains(lower, "whisper"):
		return false, false, "non_chat_model"
	default:
		return true, true, "generalist_default"
	}
}

func lookupRoleEligibilityOverride(overrides map[string]RoleEligibility, model string) (RoleEligibility, bool) {
	if len(overrides) == 0 {
		return RoleEligibility{}, false
	}
	keys := []string{
		strings.TrimSpace(model),
		strings.ToLower(strings.TrimSpace(model)),
	}
	for _, key := range keys {
		if eligibility, ok := overrides[key]; ok {
			return eligibility, true
		}
	}
	return RoleEligibility{}, false
}

// traceEnvelopeMaxBytes caps a stored provider request or response body. It was 32 KB (2c62174f,
// no recorded reason). Measured in the 2026-10-01 baseline soak: 73 of 480 model calls (every
// long-history turn) were cut, so the exact request could not be replayed for the RCA that needed it,
// while all 480 attempt-start events together took 8 MB. 256 KB keeps a full 16K-token local context
// whole. Disk is bounded by the turn_diagnostic_events retention window (retention_registry.go), and
// a body that still exceeds the cap is flagged with its real size.
const traceEnvelopeMaxBytes = 256 * 1024

// addTraceEnvelope stores raw under <prefix>_json, with <prefix>_truncated and <prefix>_bytes (the
// full size, so a truncated body still says how much was lost). An empty body adds nothing.
func addTraceEnvelope(details map[string]any, prefix string, raw []byte) {
	if len(raw) == 0 {
		return
	}
	stored, truncated := raw, false
	if len(raw) > traceEnvelopeMaxBytes {
		stored, truncated = raw[:traceEnvelopeMaxBytes], true
	}
	details[prefix+"_json"] = string(stored)
	details[prefix+"_truncated"] = truncated
	details[prefix+"_bytes"] = len(raw)
}

// loadPersistedRoutingWeights reads the user-configured routing profile from
// the runtime_settings table and applies it to the router. If no profile is
// saved (or the read fails), the router keeps its default weights.
func (s *Service) loadPersistedRoutingWeights(store *db.Store) {
	if w, ok := LoadRoutingProfile(context.Background(), store); ok {
		s.router.SetRoutingWeights(&w)
		log.Info().
			Float64("efficacy", w.Efficacy).
			Float64("cost", w.Cost).
			Float64("speed", w.Speed).
			Msg("loaded persisted routing weights")
	}
}
