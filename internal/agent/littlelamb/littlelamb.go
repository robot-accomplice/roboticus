package littlelamb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"roboticus/internal/llm"
)

// nPredict caps the constrained completion's generated tokens. A single tool
// call is small; 256 is ample headroom while bounding the worst-case latency of
// the constrained-router call. temperature 0 makes the forced selection deterministic.
const (
	nPredict       = 256
	temperature    = llm.DeterministicTemperature
	requestTimeout = 60 * time.Second
)

// ConstrainedCaller is the LittleLamb constrained tool-caller — the DEFAULT-ON
// deterministic tool-calling path (not an opt-in safety net). It speaks the bundled
// chat sidecar's non-OAI /completion endpoint with a `json_schema` constraint to
// decide tool-vs-direct and force a single valid tool call whenever the normal think
// path produced none, so tool-calling does not depend on each model emitting well-formed
// calls. It fires as the last step of a no-native-call turn.
//
// It is fail-open: every "I could not force a call" outcome returns (zero, false, nil)
// or (zero, false, err) so the call site can fall through to the existing honest-failure
// path (WeakModelFloorGuard) rather than block the turn.
type ConstrainedCaller struct {
	baseURL    string
	httpClient *http.Client
	enabled    bool
}

// New builds a ConstrainedCaller pointed at the sidecar's loopback base URL
// (e.g. "http://127.0.0.1:11436"). enabled=false makes ForceToolCall a no-op.
func New(baseURL string, enabled bool) *ConstrainedCaller {
	return &ConstrainedCaller{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: requestTimeout},
		enabled:    enabled,
	}
}

// completionRequest is the non-OAI /completion request body. On the bundled
// build, a `json_schema` field constrains the output to JSON matching the
// schema (verified live; the OAI response_format path on /v1/chat/completions
// does NOT honor it on this build, which is why LittleLamb speaks /completion).
type completionRequest struct {
	Prompt      string         `json:"prompt"`
	JSONSchema  map[string]any `json:"json_schema"`
	NPredict    int            `json:"n_predict"`
	Temperature float64        `json:"temperature"`
}

// completionResponse is the relevant slice of the /completion response. The
// constrained JSON is returned as a string in `content`.
type completionResponse struct {
	Content string `json:"content"`
}

// forcedToolCall is the shape the json_schema constrains output to.
type forcedToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Decision is the outcome of a constrained Route call.
type Decision int

const (
	// DecisionFallThrough means the router produced no actionable decision —
	// disabled, no tools offered, a transport/parse error, or an off-surface name.
	// The caller uses the existing honest-failure path.
	DecisionFallThrough Decision = iota
	// DecisionToolCall means the router selected a valid, on-surface tool; the
	// returned llm.ToolCall is rewritten onto the canonical tool-call path.
	DecisionToolCall
	// DecisionDirectAnswer means the router selected DirectAnswerAction — no tool is
	// needed, so the model's existing unconstrained answer must be KEPT, not
	// replaced by a forced tool call. This is what prevents a conversational turn
	// from being force-tooled.
	DecisionDirectAnswer
)

// Route replays a MINIMAL prompt (a short instruction naming the available tools
// plus a DIRECT_ANSWER option, the user message, AND the reply the assistant already
// drafted — NOT full agent context/history/memory; the grammar does the forcing, not
// comprehension) through the sidecar's /completion endpoint with the routing
// json_schema, and reports the routing decision. The drafted reply is what makes the
// decision context-aware: the router keeps an adequate direct answer instead of
// force-tooling a context-answerable turn (v1.3.10).
//
// Returns:
//   - (DecisionFallThrough, zero, nil) when disabled or no tools are offered;
//   - (DecisionFallThrough, zero, err) on network/parse failure or an off-surface
//     name (fail-open: the call site logs and uses the honest-failure path);
//   - (DecisionDirectAnswer, zero, nil) when the router declined a tool;
//   - (DecisionToolCall, call, nil) on a valid, on-surface forced tool call.
func (c *ConstrainedCaller) Route(ctx context.Context, conversation, assistantDraft string, tools []llm.ToolDef) (Decision, llm.ToolCall, error) {
	if c == nil || !c.enabled || len(tools) == 0 {
		return DecisionFallThrough, llm.ToolCall{}, nil
	}

	reqBody := completionRequest{
		Prompt:      buildPrompt(conversation, assistantDraft, tools),
		JSONSchema:  toolCallJSONSchema(tools),
		NPredict:    nPredict,
		Temperature: temperature,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/completion", bytes.NewReader(payload))
	if err != nil {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: completion request: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()
	if httpResp.StatusCode != http.StatusOK {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: completion returned HTTP %d", httpResp.StatusCode)
	}

	var completion completionResponse
	if err := json.NewDecoder(httpResp.Body).Decode(&completion); err != nil {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: decode completion: %w", err)
	}

	var forced forcedToolCall
	if err := json.Unmarshal([]byte(completion.Content), &forced); err != nil {
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: parse forced decision %q: %w", completion.Content, err)
	}

	name := strings.TrimSpace(forced.Name)
	if name == DirectAnswerAction {
		// The router declined a tool: keep the model's unconstrained answer.
		return DecisionDirectAnswer, llm.ToolCall{}, nil
	}
	if !toolNameInSet(name, tools) {
		// Go-side defense in depth: the grammar enum should already pin the name,
		// but a build that ignored the enum could still return an off-surface name.
		// Reject rather than dispatch a tool the agent never offered this turn.
		return DecisionFallThrough, llm.ToolCall{}, fmt.Errorf("littlelamb: forced tool %q is not in the offered tool set", name)
	}

	arguments := strings.TrimSpace(string(forced.Arguments))
	if arguments == "" || arguments == "null" {
		arguments = "{}"
	}

	return DecisionToolCall, llm.ToolCall{
		// The "text_" provenance prefix marks this as a lower-trust framework-forced
		// call (like the text-fallback path), so RecoveredFromText() is true and the
		// recovered-call exfiltration guard (blockRecoveredExfilComposition) runs on it.
		// Without the prefix the guard silently skipped every grammar-forced call.
		ID:   "text_littlelamb_forced_tool_call",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      name,
			Arguments: arguments,
		},
	}, nil
}

// buildPrompt assembles the MINIMAL router prompt: a short instruction naming
// the available tools plus the user message only. It deliberately omits the full
// agent context/history/memory — the json_schema constraint forces a valid call
// regardless of comprehension, so a fat prompt would only add latency.
func buildPrompt(conversation, assistantDraft string, tools []llm.ToolDef) string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	var b strings.Builder
	// Adequacy-first framing (v1.3.10): the router judges whether the reply the
	// assistant ALREADY drafted handles the request, rather than routing the bare
	// request in isolation. This is what stops the over-fire — a good direct answer
	// ("Paris") or normal conversation keeps DIRECT_ANSWER, and a tool is forced ONLY
	// when the draft actually fails (declines, "I can't access…", empty) and a tool
	// would let it succeed. The draft is the context the earlier message-only prompt
	// lacked, which is why it force-tooled context-answerable turns.
	b.WriteString("The assistant was given a request and drafted a reply. Decide whether the drafted reply already handles the request, or whether one of the available tools must be called to handle it.\n")
	b.WriteString("Select ")
	b.WriteString(DirectAnswerAction)
	b.WriteString(" if the drafted reply already answers or appropriately handles the request (including ordinary conversation); do NOT force a tool when the reply is already adequate.\n")
	b.WriteString("Select a tool ONLY if the drafted reply fails to handle the request (it declines, says it cannot access or retrieve something, or is empty) AND one of the available tools would let it succeed.\n")
	b.WriteString("Available tools: ")
	b.WriteString(strings.Join(names, ", "))
	b.WriteString("\n\nRecent conversation:\n")
	b.WriteString(strings.TrimSpace(conversation))
	b.WriteString("\n\nAssistant's drafted reply:\n")
	draft := strings.TrimSpace(assistantDraft)
	if draft == "" {
		draft = "(the assistant produced no reply)"
	}
	b.WriteString(draft)
	b.WriteString("\n\nRespond with the routing decision as JSON.")
	return b.String()
}

func toolNameInSet(name string, tools []llm.ToolDef) bool {
	for _, t := range tools {
		if strings.EqualFold(strings.TrimSpace(t.Function.Name), name) {
			return true
		}
	}
	return false
}
