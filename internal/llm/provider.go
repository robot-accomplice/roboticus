package llm

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Provider represents an LLM API endpoint (OpenAI, Anthropic, Ollama, Google, etc).
type Provider struct {
	Name   string    `json:"name"`
	URL    string    `json:"url"`
	Format APIFormat `json:"format"`
	// resolveKey resolves this provider's API key from the keystore.
	//
	// It lives HERE, on the provider whose key it resolves, rather than in a package-level variable
	// (KOP-107 (#341), KOP-120 (#354)). A resolver is a property of the thing being authenticated, and putting it on the
	// Provider threads it to every consumer for free: NewClient and NewEmbeddingClient already take
	// a *Provider, so no constructor signature had to change and no caller had to be rewritten.
	//
	// Unexported and untagged, so it never serializes and a Provider literal built in a test gets
	// nil -- meaning no key, which is what a test without a keystore should get.
	resolveKey KeyResolverFunc
	// APIKeyEnv removed — keys come from keystore via KeyResolver only.
	ChatPath string `json:"chat_path,omitempty"`
	// BalancePath is the provider-relative endpoint reporting remaining credit, empty when the
	// provider offers none. Consulted on provider FAILURE so a cloud fault can be attributed to
	// funding rather than guessed at (KOP-191 (#439)).
	BalancePath      string  `json:"balance_path,omitempty"`
	EmbeddingPath    string  `json:"embedding_path,omitempty"`
	EmbeddingModel   string  `json:"embedding_model,omitempty"`
	IsLocal          bool    `json:"is_local,omitempty"`
	CostPerInputTok  float64 `json:"cost_per_input_token,omitempty"`
	CostPerOutputTok float64 `json:"cost_per_output_token,omitempty"`
	// UnmeteredReason records why a non-local provider has no per-token rate. See
	// core.ProviderConfig.UnmeteredReason and SpendMeasurable below.
	UnmeteredReason string            `json:"unmetered_reason,omitempty"`
	AuthHeader      string            `json:"auth_header,omitempty"`
	AuthMode        string            `json:"auth_mode,omitempty"`       // "bearer" (default), "query", "oauth"
	APIKeyRef       string            `json:"api_key_ref,omitempty"`     // reference to keystore secret name
	OAuthClientID   string            `json:"oauth_client_id,omitempty"` // for OAuth-based providers
	ExtraHeaders    map[string]string `json:"extra_headers,omitempty"`
	TPMLimit        uint64            `json:"tpm_limit,omitempty"`
	RPMLimit        uint64            `json:"rpm_limit,omitempty"`
	TimeoutSecs     int               `json:"timeout_seconds,omitempty"`
	Behavior        ProviderBehavior  `json:"behavior,omitempty"`
	// MaxConcurrency bounds in-flight requests to this provider. 0 means unbounded
	// (every cloud/remote provider). It is set for the bundled local chat host,
	// whose llama-server has a fixed number of parallel slots: capping client-side
	// concurrency to the slot count gives each request a dedicated slot and the full
	// local timeout, so requests queue client-side instead of piling into a deep
	// server-side queue and timing out.
	MaxConcurrency int `json:"max_concurrency,omitempty"`
	// X402Enabled opts this provider into x402 micropayment-on-402. OFF by default:
	// a standard keyed provider returns HTTP 402 to mean "out of credits", which must
	// map to ErrCreditExhausted, never trigger an on-chain wallet payment.
	X402Enabled bool `json:"x402_enabled,omitempty"`
	// PromptCaching controls provider prompt caching (nil = default on for Anthropic).
	PromptCaching *bool `json:"prompt_caching,omitempty"`
	// PromptCacheTTL selects the Anthropic cache TTL ("5m", "1h", or "auto").
	PromptCacheTTL string `json:"prompt_cache_ttl,omitempty"`
}

// ProviderBehavior describes provider-specific deviations from a shared wire
// format. These are provider-profile facts, not live routing fitness signals.
type ProviderBehavior struct {
	RequireReasoningContentForToolCalls bool `json:"require_reasoning_content_for_tool_calls,omitempty"`
	RejectImageContent                  bool `json:"reject_image_content,omitempty"`
	RejectRequiredToolChoice            bool `json:"reject_required_tool_choice,omitempty"`
	// FixedTemperatureModels maps an exact model id to the only temperature it
	// accepts. Per-model because the constraint is not provider-wide; see
	// core.ProviderBehavior.FixedTemperatureModels for the measurement and for why
	// glob patterns are refused.
	FixedTemperatureModels map[string]float64 `json:"fixed_temperature_models,omitempty"`
}

// FixedTemperatureFor reports the only temperature the named model accepts, and
// whether the model declares such a constraint. Exact match on the trimmed id.
func (b ProviderBehavior) FixedTemperatureFor(model string) (float64, bool) {
	if len(b.FixedTemperatureModels) == 0 {
		return 0, false
	}
	t, ok := b.FixedTemperatureModels[strings.TrimSpace(model)]
	return t, ok
}

// APIFormat identifies which wire format a provider speaks.
type APIFormat string

const (
	FormatOpenAI          APIFormat = "openai"
	FormatOpenAIResponses APIFormat = "openai-responses"
	FormatAnthropic       APIFormat = "anthropic"
	FormatOllama          APIFormat = "ollama"
	FormatGoogle          APIFormat = "google"
)

// ValidAPIFormats is the authoritative set of wire formats the client supports, in
// canonical order. It is the single source the serializer<->endpoint coherency
// test and the per-format normalization matrices iterate, so a newly added format
// is covered everywhere instead of being silently omitted from one hand-typed
// list. serializerKindForFormat and endpointKindForFormat each map every member to
// a wire serializer and an endpoint; the coherency test asserts those two agree.
func ValidAPIFormats() []APIFormat {
	return []APIFormat{
		FormatOpenAI,
		FormatOpenAIResponses,
		FormatAnthropic,
		FormatOllama,
		FormatGoogle,
	}
}

// Message is a single chat message in the conversation.
type Message struct {
	Role             string          `json:"role"`
	Content          string          `json:"content,omitempty"`
	ContentParts     []ContentPart   `json:"content_parts,omitempty"` // multimodal; takes precedence over Content
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall      `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Metadata         json.RawMessage `json:"metadata,omitempty"`
	TopicTag         string          `json:"-"` // Set by pipeline; not sent to provider.
	ContextKind      string          `json:"-"` // Request-footprint category; not sent to provider.
	// EarlierSitting marks a message from before the session's current sitting (a pause longer
	// than the sitting gap). Set when history is loaded; not sent to provider. Only such messages
	// are split by topic and summarized: the current sitting stays verbatim.
	EarlierSitting bool `json:"-"`
	// SessionSeq is the 1-based position of a message in the session history it was built from, set
	// by the context builder for one request; 0 marks a message the builder added. Not sent to provider.
	SessionSeq int `json:"-"`
	// TurnOnly marks a message the session added during a turn that the store does not keep, so
	// the next turn's history will not have it (a system note). Not sent to provider.
	TurnOnly bool `json:"-"`
	// ToolFailed carries the executor's own verdict on a tool result, so downstream
	// consumers read the call outcome instead of re-deriving it from the output text.
	// The model-facing rendering of that verdict is the "Error: " prefix
	// Session.AddToolResultWithContentParts writes onto Content; this field is the
	// same fact in a form the framework can trust. Not sent to the provider, and not
	// serialized: the only reader is the current turn's in-memory message list.
	ToolFailed bool `json:"-"`
	// ToolStatus is the executor's TYPED outcome for a tool result (ledgervocab.ToolCallStatus*), so a
	// denial is distinguishable from a tool that broke without reading the output text. Not sent
	// to the provider, and not serialized: the only reader is the current turn's message list.
	ToolStatus string `json:"-"`
	// OutsideAuthor marks a successful tool result that an outside author wrote: mail, calendar,
	// web, Slack or MCP text (KOP-311). The agent loop sets it from tools.TaintsTurn when it adds
	// the result. The turn-taint gate and memory ingestion read this one fact, so they cannot
	// disagree about which text was untrusted. Not sent and not serialized, like ToolFailed.
	OutsideAuthor bool `json:"-"`
}

// ToolCall represents a tool invocation requested by the model.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolCallFunc `json:"function"`
}

// ToolCallFunc holds the function name and arguments for a tool call.
// Arguments is stored as a JSON string for OpenAI compatibility, but some
// providers (Ollama native) return it as a JSON object. UnmarshalJSON
// handles both formats transparently.
type ToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// UnmarshalJSON handles both string and object formats for Arguments.
// OpenAI returns: {"name": "foo", "arguments": "{\"key\": \"val\"}"}
// Ollama returns: {"name": "foo", "arguments": {"key": "val"}}
func (f *ToolCallFunc) UnmarshalJSON(data []byte) error {
	// Try the standard string format first (most common).
	type plain struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	var p plain
	if err := json.Unmarshal(data, &p); err == nil && p.Name != "" {
		// Check if Arguments looks like it was parsed as empty string
		// when the JSON actually had an object. This happens when the
		// json decoder encounters {"arguments": {}} and the target is string.
		f.Name = p.Name
		f.Arguments = p.Arguments
		if f.Arguments != "" {
			return nil
		}
	}

	// Fallback: Arguments might be a raw JSON object (Ollama native format).
	var raw struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Name = raw.Name
	if len(raw.Arguments) > 0 && raw.Arguments[0] == '{' {
		// It's a JSON object — stringify it for uniform handling.
		f.Arguments = string(raw.Arguments)
	} else if len(raw.Arguments) > 0 && raw.Arguments[0] == '"' {
		// It's a JSON string — unquote it.
		var s string
		if err := json.Unmarshal(raw.Arguments, &s); err == nil {
			f.Arguments = s
		}
	}
	return nil
}

// ToolDef describes a tool available to the model.
type ToolDef struct {
	Type     string      `json:"type"`
	Function ToolFuncDef `json:"function"`
}

// ToolFuncDef is the function schema for a tool definition.
type ToolFuncDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolChoice controls provider-native tool-use disposition when the wire
// format supports it. Empty means provider default; Auto lets the model decide;
// Required requires at least one tool call from the supplied tool set.
type ToolChoice string

const (
	ToolChoiceAuto     ToolChoice = "auto"
	ToolChoiceRequired ToolChoice = "required"
	ToolChoiceNone     ToolChoice = "none"
)

// Request is a provider-agnostic inference request.
type Request struct {
	Model       string     `json:"model"`
	Messages    []Message  `json:"messages"`
	Tools       []ToolDef  `json:"tools,omitempty"`
	ToolChoice  ToolChoice `json:"-"`
	Temperature *float64   `json:"temperature,omitempty"`
	MaxTokens   int        `json:"max_tokens,omitempty"`
	Stream      bool       `json:"stream,omitempty"`
	Stop        []string   `json:"stop,omitempty"`
	// IntentClass carries the classified intent for per-(model, intent) quality
	// tracking. Set by the pipeline before inference. Not sent to the provider.
	IntentClass string `json:"-"`
	// NoEscalate disables confidence escalation, cache reads, and cache writes.
	// Set during exercise/baseline runs where we need to measure a specific
	// model's raw capability — no cache hits, no fallback contamination, no
	// polluting the cache with synthetic prompts.
	NoEscalate bool `json:"-"`
	// NoReasoning asks a local hybrid-reasoning model to answer without a reasoning phase, for
	// short structured calls whose token limit a reasoning phase would use up before any answer
	// (measured 2026-12-09: 80 of 80 tokens on reasoning, empty content). Sent to local providers
	// only, as the chat template variable enable_thinking=false; a template without that variable
	// ignores it. Not sent to the provider as a field.
	NoReasoning bool `json:"-"`
	// ReasoningEffort requests an explicit reasoning effort level ("none", "low",
	// "medium", "high") on OpenAI-compatible endpoints (Strata, llama.cpp, cloud
	// reasoning models). Empty omits the field so the provider's default applies (#28).
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// AgentRole carries the execution role for this request ("orchestrator" or
	// "subagent"). Routing uses it to apply role-specific model eligibility and
	// diagnostics. Not sent to the provider.
	AgentRole string `json:"-"`
	// TurnWeight carries the pipeline-selected request weight (light, standard,
	// heavy) so routing can apply the same envelope semantics the pipeline used
	// to shape the request. Not sent to the provider.
	TurnWeight string `json:"-"`
	// TaskIntent carries the pipeline-synthesized task intent label
	// (conversational, question, task, code, creative, general). It is the
	// authoritative task-fit signal for request-aware routing and diagnostics.
	// Not sent to the provider.
	TaskIntent string `json:"-"`
	// TaskComplexity carries the pipeline-synthesized task complexity label
	// (simple, moderate, complex, specialist). Routing consumes this before any
	// heuristic reconstruction from assembled request shape. Not sent to the
	// provider.
	TaskComplexity string `json:"-"`
	// Channel carries the originating channel ("listen", "telegram", "api", etc.)
	// for local KV-cache slot pinning. Not sent to the provider.
	Channel string `json:"-"`
	// CacheSlot pins the request to a specific llama.cpp KV cache slot (id_slot)
	// on local OpenAI-compatible servers so background calls do not evict warm
	// interactive slots. Nil omits id_slot.
	CacheSlot *int `json:"-"`
	// ModelCallTimeout bounds one provider/model HTTP inference call. It resets
	// for each Complete call, including post-tool and reflection calls, and is
	// distinct from whole-turn or CLI wait budgets. Not sent to the provider.
	ModelCallTimeout time.Duration `json:"-"`
	// ContextBudget is the active turn-envelope budget used to assemble this
	// request. It is internal RCA/dashboard evidence and is not sent to providers.
	ContextBudget int `json:"-"`
	// ContextWindow is the resolved model's total context window in tokens (0 = unknown).
	// Used with PromptTokens to derive the remaining output room for local providers.
	// Not sent to the provider.
	ContextWindow int `json:"-"`
	// PromptTokens is the estimated token count of this request's prompt (messages + tools).
	// Used with ContextWindow to derive remaining output room for local providers.
	// Not sent to the provider.
	PromptTokens int `json:"-"`
	// OccupancyLedger carries the live Context Occupancy System ledger for this
	// request, including participant token mutations (KOP-184). Not sent to the provider.
	OccupancyLedger *ContextLedger `json:"-"`
	// AvoidRoutes lists "provider/model" routes the selector must SKIP for this
	// request when a viable alternative exists — the agent loop populates it after a
	// same-route no-progress churn so the next inference advances to a fallback route
	// instead of re-churning the dead one (F-A5). Never strands: if avoiding would
	// leave zero candidates, the avoidance is ignored. Not sent to the provider.
	AvoidRoutes []string `json:"-"`
}

// Response is a provider-agnostic inference response.
type Response struct {
	ID               string     `json:"id"`
	Model            string     `json:"model"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallRecoveryShapes names the text matcher(s) that recovered ToolCalls from assistant
	// TEXT when the native tool channel came back empty; empty when the model used the native
	// channel properly.
	//
	// It rides on the Response because the recovery happens in unmarshalResponse, which has no
	// context and so cannot reach the inference observer. The fact therefore travels to a layer
	// that can record it, instead of being logged and lost: the recovery WAS instrumented, but only
	// to a log line, so "does the documented {\"tool_call\"} format earn its place in the prompt?"
	// could not be answered from recorded state at all. 12 recoveries sit in the production log
	// with no shape attached, which is why this exists.
	ToolCallRecoveryShapes []string `json:"tool_call_recovery_shapes,omitempty"`
	FinishReason           string   `json:"finish_reason"`
	Usage                  Usage    `json:"usage"`
	// DecodeTokensPerSec is the model's real GENERATION rate, as reported by the runtime that
	// produced the tokens. Zero when the provider does not report it.
	//
	// It exists because deriving it is not possible from the outside. Output tokens over total
	// latency includes prompt evaluation, which for a short answer after a long prefill yields
	// a number like 0.4 that is arithmetically true and, printed under a heading meaning decode
	// speed, reads as the framework crippling the model. tok/s has one established meaning and
	// only the runtime can measure it: llama.cpp reports prompt-eval and generation separately
	// precisely because they are different quantities.
	//
	// Zero rather than a substituted estimate. A provider that does not report its decode rate
	// leaves the question unanswered, and an unanswered question must not be filled in with a
	// different measurement wearing the same name.
	DecodeTokensPerSec float64 `json:"decode_tokens_per_sec,omitempty"`
	// PrefillMs and PrefillTokens are the OTHER half of the same measurement: the wall time the
	// runtime spent evaluating the prompt, and the number of prompt tokens it evaluated. Without
	// them the decode rate answers "how fast does it generate" and nothing answers "where did the
	// time go", which is the question a latency budget actually asks. Zero when unreported.
	PrefillMs     float64 `json:"prefill_ms,omitempty"`
	PrefillTokens int     `json:"prefill_tokens,omitempty"`

	// Metadata set by the service — not from the provider wire format.
	Provider  string `json:"-"` // provider name that produced this response
	IsLocal   bool   `json:"-"` // whether the provider is local
	LatencyMs int64  `json:"-"` // inference latency in milliseconds
}

// Usage tracks token consumption for cost accounting.
type Usage struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_tokens,omitempty"`
	CacheReadTokens     int `json:"cache_read_tokens,omitempty"`
}

// Cost returns the estimated cost based on provider pricing.
func (u Usage) Cost(p *Provider) float64 {
	return float64(u.InputTokens)*p.CostPerInputTok + float64(u.OutputTokens)*p.CostPerOutputTok
}

// SpendMeasurable reports whether a call to this provider produces a cost figure that MEANS
// something. It is the guard against the one arithmetic that silently disables the daily
// inference ceiling: Cost above is the only term ever written to inference_costs.cost, there is
// no provider-reported cost anywhere, so a paid provider with no configured rate makes every
// call record 0.00 and `spent < budget` true forever.
//
// The distinction this draws is between a zero that is TRUE and a zero that is MISSING:
//
//   - a local provider bills nothing, so 0.00 is the correct cost;
//   - a provider with a real rate is priced, so the arithmetic works;
//   - a provider whose billing is not per-token at all (a flat subscription capped by plan) is
//     declared with UnmeteredReason, which records that the zero was a decision and where the
//     real bound lives;
//   - anything else is a paid provider we cannot account for, and is NOT measurable.
//
// Callers must not read a false result as "free". It means "spend here is invisible to the
// ceiling", which is why the unattended path refuses rather than proceeds.
func (p *Provider) SpendMeasurable() bool {
	if p == nil {
		return false
	}
	return p.IsLocal || p.CostPerInputTok > 0 || p.CostPerOutputTok > 0 || p.UnmeteredReason != ""
}

// StreamChunk is a single piece of a streaming response.
type StreamChunk struct {
	Delta        string     `json:"delta"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason,omitempty"`
	Usage        *Usage     `json:"usage,omitempty"`
}

// Completer is the core abstraction: send a request, get a response.
// Implementations handle format translation internally.
type Completer interface {
	Complete(ctx context.Context, req *Request) (*Response, error)
	Stream(ctx context.Context, req *Request) (<-chan StreamChunk, <-chan error)
}
