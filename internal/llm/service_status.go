// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"roboticus/internal/core"
)

type ProviderStatus struct {
	Name          string       `json:"name"`
	State         CircuitState `json:"state"`
	Format        APIFormat    `json:"format"`
	IsLocal       bool         `json:"is_local"`
	HealthState   string       `json:"health_state"`
	Evidence      string       `json:"evidence"`
	Reason        string       `json:"reason,omitempty"`
	CreditTripped bool         `json:"credit_tripped"` // paused after a 402; routing avoids it until topped up
	CreditProbing bool         `json:"credit_probing"` // a recovery probe is in flight to detect a top-up
}

// ResetBreaker resets the circuit breaker for a named provider.
// Returns an error if the provider does not exist.
func (s *Service) ResetBreaker(providerName string) error {
	if _, ok := s.providers[providerName]; !ok {
		return fmt.Errorf("unknown provider: %s", providerName)
	}
	s.breakers.Get(providerName).Reset()
	// An operator reset is the manual "I've topped this up" signal — drop the
	// durable funding record SYNCHRONOUSLY so it does not re-exclude the provider on
	// restart (the async path no-ops without a bgWorker, which is how a reset failed
	// to stick).
	s.clearFundingTripSync(providerName)
	return nil
}

// ResetAllBreakers resets every provider's circuit breaker and clears all durable
// credit-trips — the operator "reset all" all-clear. Returns the number of breakers
// reset. Unlike Breakers().ResetAll() alone, it also clears the durable funding
// record so a topped-up account is not re-excluded on the next restart.
func (s *Service) ResetAllBreakers() int {
	if s == nil {
		return 0
	}
	n := 0
	if s.breakers != nil {
		n = s.breakers.ResetAll()
	}
	s.clearAllFundingSync()
	return n
}

// RecoverBreakerOnHealth closes a provider's breaker in response to a verified
// health signal (e.g. the bundled chat sidecar reporting healthy + passing a
// generation probe), without overriding an operator force-open or a real credit
// trip. It is the auto-recovery path for a stuck-open breaker on a sole local
// route: unlike ResetBreaker it is NOT an operator action, so it does not clear
// the durable funding record. Returns true when it actually cleared a
// tripped/failing breaker (for an honest "recovered" log at the call site).
func (s *Service) RecoverBreakerOnHealth(providerName string) bool {
	if s == nil || s.breakers == nil {
		return false
	}
	return s.breakers.RecoverProviderOnHealth(providerName)
}

// ForceOpenBreaker force-opens the circuit breaker for a named provider.
// Unlike normal open, this is only cleared by an explicit Reset call.
func (s *Service) ForceOpenBreaker(providerName string) error {
	if _, ok := s.providers[providerName]; !ok {
		return fmt.Errorf("unknown provider: %s", providerName)
	}
	s.breakers.Get(providerName).ForceOpen()
	return nil
}

// Router returns the service's model router for external use (e.g., routing eval).
func (s *Service) Router() *Router {
	return s.router
}

// ApplyModelPolicies refreshes lifecycle-state policy on the live router.
func (s *Service) ApplyModelPolicies(policies map[string]ModelPolicy) {
	if s == nil || s.router == nil {
		return
	}
	s.router.ApplyModelPolicies(policies)
}

// SetChatHostBackend records the active bundled chat-host offload backend, published by
// the daemon when the chat sidecar serves: "vulkan-gpu" when the bundled GPU (Vulkan)
// binary serves, "metal" on macOS (the CPU binary uses Metal), "cpu" otherwise. This is
// the live ACTIVE backend (which binary actually served), not the configured GpuLayers.
func (s *Service) SetChatHostBackend(backend string) {
	s.chatHostBackend.Store(backend)
	activeChatHostBackend.Store(backend)
}

// activeChatHostBackend mirrors the serving Service's backend at package scope so
// callers that hold no Service reference can still tell the truth about the host.
// The failure presenter is the motivating caller: it runs from pipeline code that
// reaches llm through package-level probes (see BundledChatSidecarLoading), and
// before this it simply ASSERTED the local model "runs on CPU today" (KOP-190 (#438)). On
// macOS that is false: the bundled CPU binary is Metal-accelerated, so the honest
// answer was available and never asked for.
var activeChatHostBackend atomic.Value

// Backend labels published by the daemon when the bundled chat sidecar serves.
const (
	ChatHostBackendMetal     = "metal"
	ChatHostBackendVulkanGPU = "vulkan-gpu"
	ChatHostBackendCPU       = "cpu"
)

// ActiveChatHostBackend reports the backend that actually served, or "" when the
// bundled chat host has not reported one (no bundled host, or not started/served).
// Empty means UNKNOWN and callers must not assert hardware facts from it.
func ActiveChatHostBackend() string {
	if v, ok := activeChatHostBackend.Load().(string); ok {
		return v
	}
	return ""
}

// ChatHostBackendIsGPUAccelerated reports whether the named backend offloads to the GPU.
//
// Derived from the daemon's publishing CONVENTION rather than an enumeration of known
// backends: chatGPUBackendLabel emits "<id>-gpu" for every GPU binary it can build
// (cuda, rocm, sycl, vulkan), so a hardcoded list silently goes stale the moment another
// backend ships. An earlier version listed only metal and vulkan-gpu, which would have
// told a CUDA or ROCm user their GPU-offloaded host was not accelerated — reintroducing
// the exact false hardware claim KOP-190 (#438) exists to remove.
//
// Metal is special-cased because it is the one GPU path NOT published with the suffix:
// on macOS the bundled "CPU" binary embeds Metal and publishes plain "metal".
func ChatHostBackendIsGPUAccelerated(backend string) bool {
	return backend == ChatHostBackendMetal || strings.HasSuffix(backend, "-gpu")
}

// ChatHostBackend returns the active bundled chat-host offload backend, or "" when the
// bundled chat host has not reported one yet (no bundled host, or not started/served).
func (s *Service) ChatHostBackend() string {
	if v, ok := s.chatHostBackend.Load().(string); ok {
		return v
	}
	return ""
}

// Primary returns the configured primary model name.
func (s *Service) Primary() string {
	s.cfgMu.RLock()
	p := s.primary
	s.cfgMu.RUnlock()
	return p
}

// MaintenanceModel returns the model that background/maintenance callers (memory
// distillation, turn analysis, ...) must pin, so the complexity router never re-decides a
// context-free background call onto a cloud fallback (foundation RCA CC-4). It is the
// configured local primary today; named separately so the maintenance route has one place to
// diverge from Primary if that ever becomes desirable (no speculative config now).
func (s *Service) MaintenanceModel() string {
	return s.Primary()
}

// ModelCallTimeout returns the effective per-inference-call timeout for a model,
// resolved from its provider client (provider override → local 300s → cloud
// 120s). It is the unit the ReAct loop budget is derived from so a slow local
// model is not killed mid-call by a model-blind wall-clock deadline. Returns 0
// when the model's provider is not configured, letting callers fall back to
// their own default.
func (s *Service) ModelCallTimeout(model string) time.Duration {
	provider := model
	if i := strings.Index(model, "/"); i >= 0 {
		provider = model[:i]
	}
	if client, ok := s.providers[provider]; ok && client != nil {
		if client.defaultTimeout > 0 {
			return client.defaultTimeout
		}
		return defaultProviderTimeout(client.provider)
	}
	return 0
}

// RouteIsLocal reports whether the given model resolves to a LOCAL provider (the
// bundled chat host, Ollama, etc.). Background maintenance callers use it to skip
// bounded-deadline classify calls a slow CPU-bound local model cannot meet — a
// doomed call that, repeated on a heartbeat, storms the inference path and trips
// the local breaker (RCA 2026-06-26: the workspace judge's 6s call to the local
// primary was the delayed-start storm driver). It resolves the route the call
// would ACTUALLY take, not whether some cloud provider is merely configured. An
// empty/unresolvable model returns false (treated as non-local) so a caller that
// cannot identify its route does not silently disable itself.
func (s *Service) RouteIsLocal(model string) bool {
	provider := model
	if i := strings.Index(model, "/"); i >= 0 {
		provider = model[:i]
	}
	if client, ok := s.providers[provider]; ok && client != nil && client.provider != nil {
		return client.provider.IsLocal
	}
	return false
}

// EffectiveRouteIsLocal reports whether the route this turn will ACTUALLY take is
// local, honoring a per-turn model override (core.WithModelOverride) exactly as
// Complete() routes — so a caller gating on "is this a slow local route" can never
// disagree with where the inference actually goes. It falls back to the configured
// primary when no override is set.
//
// This is the SINGLE systemic resolution of the effective route; callers must not
// re-derive "is local" from Primary() (the F28 blind spot: a cloud-primary host with
// an agency/prefer-local turn overrides to the bundled chat route, yet a Primary()-
// based gate still read the cloud primary and let the post-success guard
// re-runs storm the one slow local slot).
// tools must be the turn's selected tool set, because routing eligibility is tool-gated and the
// serving model changes with it.
//
// It used to fall back to s.Primary(), the CONFIGURED primary, which is not a claim about routing.
// That is the same wrong authority the context-window sizer used, and here it did real damage:
// every turn served by a cloud model was still marked a slow LOCAL route, so the #29 latency clamp
// applied. The clamp only bites when its ceiling is below the budget, and with the window wrongly
// sized to the local 3B (12288) the ceiling (DefaultSlowRouteContextBudget, also 12288) never bit.
// The moment the window was corrected to 65536/49152, this misclassification clamped it straight
// back to 12288 and silently undid the fix. Recorded live: context_budget_resolved reported
// input_budget=49152 while the assembly still worked from ~12288.
func (s *Service) EffectiveRouteIsLocal(ctx context.Context, tools []ToolDef) bool {
	model := core.ModelOverrideFromCtx(ctx)
	if model == "" {
		model = s.PlannedModel(ctx, tools)
	}
	if model == "" {
		model = s.Primary()
	}
	return s.RouteIsLocal(model)
}

// Fallbacks returns the ordered fallback model list.
func (s *Service) Fallbacks() []string {
	s.cfgMu.RLock()
	fb := append([]string(nil), s.fallbacks...)
	s.cfgMu.RUnlock()
	return fb
}

// Breakers returns the circuit breaker registry for metascore routing.
func (s *Service) Breakers() *BreakerRegistry {
	return s.breakers
}

// CapacityTracker returns nil — capacity is tracked per-provider in the router, not the service.
// Metascore routing works without capacity data (headroom defaults to 1.0).
func (s *Service) CapacityTracker() *CapacityTracker {
	return nil
}

// modelSupportsTools uses configured/provider metadata only.
// Unknown models default to tool-capable so routing truth is driven by
// configuration and measured behavior, not hidden binary model-name opinions.
func modelSupportsTools(model string, allowlist, blocklist []string) bool {
	lower := strings.ToLower(model)

	// Config allowlist takes precedence over blocklist.
	for _, a := range allowlist {
		if strings.Contains(lower, strings.ToLower(a)) {
			return true
		}
	}

	for _, b := range blocklist {
		if strings.Contains(lower, strings.ToLower(b)) {
			return false
		}
	}

	return true
}

// clientHonorsRequiredToolChoice reports whether tool_choice=required is actually
// sent to the provider rather than downgraded to auto. Mirrors the downgrade in
// openAICompatibleToolChoice so the ignored-required detection only fires when the
// model genuinely received (and disregarded) the forced-tool instruction.
func clientHonorsRequiredToolChoice(client *Client, model string) bool {
	if client == nil || client.provider == nil {
		return false
	}
	providerRejects := client.provider.Format == FormatOllama || client.provider.Behavior.RejectRequiredToolChoice
	if providerRejects || modelRejectsRequiredToolChoice(model) {
		return false
	}
	return true
}

func requestRejectedUnsupportedTools(err error, rawResponse []byte) bool {
	msg := strings.ToLower(strings.TrimSpace(errStringWithRaw(err, rawResponse)))
	if msg == "" {
		return false
	}
	return strings.Contains(msg, "support tools") ||
		strings.Contains(msg, "tools are not supported") ||
		strings.Contains(msg, "does not support tools") ||
		strings.Contains(msg, "tool use is not supported")
}

func errStringWithRaw(err error, rawResponse []byte) string {
	var parts []string
	if err != nil {
		parts = append(parts, err.Error())
	}
	if len(rawResponse) > 0 {
		parts = append(parts, string(rawResponse))
	}
	return strings.Join(parts, " ")
}

// Status returns the health of all providers (for /api/health).
// providers is write-once (set only in NewService), so concurrent reads are safe.
func (s *Service) Status() []ProviderStatus {
	var statuses []ProviderStatus

	for name, client := range s.providers {
		cb := s.breakers.Get(name)
		healthState, reason := providerHealthFromCircuit(cb.State())
		statuses = append(statuses, ProviderStatus{
			Name:          name,
			State:         cb.State(),
			Format:        client.provider.Format,
			IsLocal:       client.provider.IsLocal,
			HealthState:   healthState,
			Evidence:      "circuit_breaker_only",
			Reason:        reason,
			CreditTripped: cb.IsCreditTripped(),
			CreditProbing: cb.IsCreditProbing(),
		})
	}
	return statuses
}

func providerHealthFromCircuit(state CircuitState) (string, string) {
	switch state {
	case CircuitOpen:
		return "unavailable", "circuit breaker is open"
	case CircuitHalfOpen:
		return "degraded", "circuit breaker is half-open"
	default:
		return "unknown", "no live provider reachability probe attached to this status"
	}
}

// hashRequest fingerprints a request for in-flight deduplication: identical
// concurrent requests collapse onto one provider call. (Formerly shared with
// the semantic response cache, removed in v1.1.1 — dedup is a concurrency
// concern, not a response-replay one.)
//
// The key covers every Request field (KOP-439). The JSON form of req carries the
// wire fields, including every wire field of each Message; dedupKeyFields adds the
// fields the wire omits but routing and the call itself read. A field missing from
// the key lets one caller receive an answer computed for a different request; an
// extra field costs at most one call that could have been shared.
func hashRequest(req *Request) (string, error) {
	b, err := json.Marshal(dedupKeyFields{
		Wire:             req,
		ToolChoice:       req.ToolChoice,
		IntentClass:      req.IntentClass,
		NoEscalate:       req.NoEscalate,
		NoReasoning:      req.NoReasoning,
		AgentRole:        req.AgentRole,
		TurnWeight:       req.TurnWeight,
		TaskIntent:       req.TaskIntent,
		TaskComplexity:   req.TaskComplexity,
		ModelCallTimeout: req.ModelCallTimeout,
		ContextBudget:    req.ContextBudget,
		ContextWindow:    req.ContextWindow,
		PromptTokens:     req.PromptTokens,
		AvoidRoutes:      req.AvoidRoutes,
		Channel:          req.Channel,
		CacheSlot:        req.CacheSlot,
	})
	if err != nil {
		return "", fmt.Errorf("dedup key: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// dedupKeyFields is the dedup-key form of a Request: the wire form plus the
// Request fields tagged `json:"-"`.
type dedupKeyFields struct {
	Wire             *Request      `json:"wire"`
	ToolChoice       ToolChoice    `json:"tool_choice"`
	IntentClass      string        `json:"intent_class"`
	NoEscalate       bool          `json:"no_escalate"`
	NoReasoning      bool          `json:"no_reasoning"`
	AgentRole        string        `json:"agent_role"`
	TurnWeight       string        `json:"turn_weight"`
	TaskIntent       string        `json:"task_intent"`
	TaskComplexity   string        `json:"task_complexity"`
	ModelCallTimeout time.Duration `json:"model_call_timeout"`
	ContextBudget    int           `json:"context_budget"`
	ContextWindow    int           `json:"context_window"`
	PromptTokens     int           `json:"prompt_tokens"`
	AvoidRoutes      []string      `json:"avoid_routes"`
	Channel          string        `json:"channel"`
	CacheSlot        *int          `json:"cache_slot"`
}

// ChatRouteConfigured reports whether the configured chat routes (the primary, then the
// fallbacks, as the router builds them) hold at least one route whose provider is registered
// and can authenticate. It is a configuration check: it calls no provider, so a local model
// server that is configured but not running still counts. The dashboard's first-run
// checklist reads it to mark "Set up an AI model" done.
func (s *Service) ChatRouteConfigured() bool {
	chain, err := s.buildProviderChain(&Request{Model: s.Primary()})
	if err != nil {
		return false
	}
	for _, pm := range chain {
		if client, ok := s.providers[pm.provider]; ok && providerHasResolvableKey(client.provider) {
			return true
		}
	}
	return false
}
