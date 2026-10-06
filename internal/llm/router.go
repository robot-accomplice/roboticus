package llm

import (
	"sync"
	"sync/atomic"
)

// ModelTier classifies models by capability for routing decisions.
type ModelTier int

const (
	TierSmall    ModelTier = iota // fast, cheap, simple tasks
	TierMedium                    // balanced
	TierLarge                     // capable, more expensive
	TierFrontier                  // most capable, highest cost
)

const (
	defaultAccuracyFloor         = 0.5
	defaultRoutingEvidenceMinObs = 5
	defaultLatencyBudgetFraction = 1.0
)

// Router selects the best model for a given request based on complexity
// heuristics. When MetascoreSelector is set, it overrides the heuristic
// path with a runtime-feedback-driven selection.
type Router struct {
	modelsMu   sync.RWMutex
	models     []RouteTarget
	costAware  bool
	localFirst bool
	roundRobin bool
	// mode and primary carry the configured routing strategy. Without them the
	// validated models.routing.mode setting reached config validation and stopped
	// there, so `mode = "primary"` silently did nothing and scoring always ran.
	mode            string
	primary         string
	accuracyFloor   float64
	accuracyMinObs  int
	latencyBudgetMs int64
	toolAllowlist   []string
	toolBlocklist   []string

	// roundRobinIdx is atomically incremented for round-robin selection.
	roundRobinIdx atomic.Uint64

	// override, when set, bypasses all routing logic and returns the
	// specified model directly. Protected by overrideMu.
	override   string
	overrideMu sync.RWMutex

	// MetascoreSelector, when non-nil, is used instead of heuristic routing.
	// Set via Router.EnableMetascoreRouting.
	MetascoreSelector func(targets []RouteTarget, req *Request) *ModelProfile

	// routingWeights holds user-configured axis weights for metascore routing.
	// Protected by overrideMu (reused to avoid a second mutex).
	routingWeights *RoutingWeights

	// intentQuality holds per-(model,intent) quality priors and observations so
	// request-aware routing can score candidates for the current task class
	// rather than only against a global average.
	intentQuality *IntentQualityTracker
}

// RouteTarget pairs a model name with its provider and tier.
type RouteTarget struct {
	Model                string
	Provider             string
	Tier                 ModelTier
	IsLocal              bool
	Cost                 float64 // cost per 1K output tokens (for sorting)
	State                string
	PrimaryReasonCode    string
	ReasonCodes          []string
	HumanReason          string
	EvidenceRefs         []string
	PolicySource         string
	OrchestratorEligible bool
	SubagentEligible     bool
	EligibilityReason    string
}

// RouterConfig controls routing behavior.
type RouterConfig struct {
	CostAware             bool
	LocalFirst            bool
	RoundRobin            bool
	AccuracyFloor         float64
	AccuracyMinObs        int
	PerProviderTimeoutSec int
	LatencyBudgetFraction float64
	// Mode is the configured models.routing.mode strategy and Primary the model it
	// pins to. Both must be supplied for RoutingModePrimary to have any effect.
	Mode    string
	Primary string
}

// NewRouter creates a model router with the given targets.
func NewRouter(targets []RouteTarget, cfg RouterConfig) *Router {
	minObs := max(cfg.AccuracyMinObs, 0)
	return &Router{
		models:          targets,
		costAware:       cfg.CostAware,
		localFirst:      cfg.LocalFirst,
		roundRobin:      cfg.RoundRobin,
		mode:            cfg.Mode,
		primary:         cfg.Primary,
		accuracyFloor:   effectiveAccuracyFloor(cfg.AccuracyFloor),
		accuracyMinObs:  minObs,
		latencyBudgetMs: effectiveLatencyBudgetMs(cfg.PerProviderTimeoutSec, cfg.LatencyBudgetFraction),
	}
}

func effectiveAccuracyFloor(v float64) float64 {
	if v <= 0 {
		return defaultAccuracyFloor
	}
	return clamp01(v)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func effectiveLatencyBudgetMs(timeoutSec int, fraction float64) int64 {
	if timeoutSec <= 0 {
		return 0
	}
	if fraction <= 0 {
		fraction = defaultLatencyBudgetFraction
	}
	return int64(float64(timeoutSec*1000) * fraction)
}
