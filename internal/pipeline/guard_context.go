package pipeline

import (
	"encoding/json"
	"roboticus/internal/db"
	"strconv"
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// GuardContext provides rich context for guards that need more than just the
// response text. Guards implementing ContextualGuard receive this context;
// simple text-only guards implement the base Guard interface.
type GuardContext struct {
	// UserPrompt is the effective prompt used for proof obligations. Short
	// correction turns may include policy-only prior context so guards enforce
	// the same action class selected by turn-envelope policy.
	UserPrompt string

	// OriginalUserPrompt is the literal user message that triggered this
	// inference, preserved for diagnostics and guards that need exact wording.
	OriginalUserPrompt string

	// Intents are the classified intent labels for the user message.
	// Populated by the IntentClassifier (Phase 3). Empty until classifier is wired.
	Intents []string

	// ToolResults are (tool_name, output) pairs from tool calls in this turn.
	ToolResults []ToolResultEntry

	// MemoryContext and MemoryIndex are the retrieval artifacts injected into
	// the current model request. They are evidence inputs for memory-backed
	// tasks even when no explicit memory tool call is needed.
	MemoryContext string
	MemoryIndex   string

	// SelectedToolNames are the tool names selected for the current LLM request
	// before execution. They prove capability availability; ToolResults prove
	// execution outcome.
	SelectedToolNames []string

	// FullToolNames is the FULL tool surface reachable this turn: the selected
	// names plus the catalog tools the model can load on demand via request_tools.
	// SelectedToolNames is the per-turn lightweight band (which a focused/light
	// envelope may narrow to a handful of tools); FullToolNames is the complete
	// capability the agent actually has. A capability/authority denial framed as a
	// PERMANENT boundary is FALSE when this full surface supports the denied action
	// — the lightweight band is a per-turn budget, not a capability limit. Empty
	// when the catalog was not populated (no false-permanence grounding then).
	FullToolNames []string

	// RequiredActionEvidence is the pipeline-owned operation-class proof
	// obligation for this turn. Guards consume this before lexical fallbacks so
	// finalization follows structured pipeline state rather than re-parsing
	// operator wording.
	RequiredActionEvidence []string

	// AgentName is the configured agent display name.
	AgentName string

	// Autonomous marks a turn executed by the agency/cron path (not a user
	// message). On autonomous tasks an honest capability denial ("I can't fully
	// do this — the tool I'd need isn't available") must be allowed to complete
	// with an honest result instead of being retried into exhaustion: the coarse
	// capability-denial false-denial over-fires here (recorded: production wasted
	// 11 retries on an agency memory-diagnose; revived cron briefings exhausted
	// the guard). Other truth guards still apply on autonomous turns.
	Autonomous bool

	// ResolvedModel is the LLM model used for this inference.
	ResolvedModel string

	// PreviousAssistant is the last assistant message before this turn.
	PreviousAssistant string

	// PriorAssistantMessages contains all prior assistant messages in the session.
	PriorAssistantMessages []string

	// SubagentNames are the lowercase names of all configured subagents.
	SubagentNames []string

	// SemanticScores are pre-computed classifier scores keyed by category name.
	// Values are (score, trust_level) pairs. Populated by semantic classifier.
	SemanticScores map[string]float64

	// semanticScorer computes embedding-backed guard category scores for the
	// response. Set by the pipeline when building the context; nil for
	// manually-constructed contexts, which then skip semantic scoring.
	semanticScorer *GuardSemanticClassifier

	// intentClassifier supersedes the keyword IntentRegistry for user-prompt
	// intent (Rule 8: one authoritative classifier). The keyword path is the
	// fallback only when the semantic classifier abstains (low margin / no
	// embedder).
	intentClassifier *SemanticIntentClassifier

	// DelegationProvenance tracks subagent lifecycle events in this turn.
	DelegationProvenance DelegationProvenance

	// ConfiguredAccessSummary is the runtime configured-access snapshot for the
	// turn (model-facing grounding). The grounding judge uses it to adjudicate
	// honest capability denials. Empty when not a configured-access turn.
	ConfiguredAccessSummary string

	// DestinationRoot is the resolved writable root for the current
	// artifact-authoring turn. Artifact-write claims must prove writes under
	// this root when it is present.
	DestinationRoot string

	// InspectionRoots are the resolved filesystem roots for the current
	// focused inspection turn, including prior-root carry-forward when the
	// operator says "still in that tree" or equivalent.
	InspectionRoots []string

	// EvidenceProjectionPass marks a guard re-validation of FRAMEWORK-projected
	// evidence content (the B4 evidence-delivery recovery), as opposed to model
	// output. Echo-style guards must not reject projected evidence: it is
	// constructed from real tool results by design, and its surface form
	// ("From <url>: <fragment>") is indistinguishable from the model raw-echo
	// anti-pattern those guards exist to catch.
	EvidenceProjectionPass bool
}

// ToolResultEntry pairs a tool name with its output.
type ToolResultEntry struct {
	ToolName string
	Output   string
	// CallFailed is the executor's verdict on this call, carried through from
	// Session.AddToolResult rather than inferred from Output. It answers only
	// "did the call fail"; whether a SUCCESSFUL call returned a failure payload
	// (an HTTP error page, a policy denial) is a separate, typed question.
	CallFailed bool
	// Status is the executor's TYPED outcome (db.ToolCallStatus*). It answers WHICH outcome,
	// which is how a framework denial is told from a tool that broke -- a question that used to
	// be answered by matching phrases in Output.
	Status        string
	Metadata      json.RawMessage
	ArtifactProof *agenttools.ArtifactProof
	ReadProof     *agenttools.ArtifactReadProof
	Inspection    *agenttools.InspectionProof
}

// toolResultSignalsPolicyOrSandboxDenial reports whether the FRAMEWORK refused this call --
// policy authority, sandbox confinement, or the tool not being on this turn's surface.
//
// It reads the executor's recorded status. It previously matched the tool OUTPUT against a list
// of sentences ("absolute paths must be in allowed_paths list", "not in allowed paths",
// "requires operator authority", "path escapes workspace boundary", ...), reconstructing by
// grepping English a fact that internal/agent/policy and internal/agent/tools had each already
// established. That coupling was invisible and unfalsifiable: reword any one of those errors and
// the guard silently stopped detecting the denial, with no test and no log to say so.
func toolResultSignalsPolicyOrSandboxDenial(tr ToolResultEntry) bool {
	return db.ToolCallStatusIsDenial(tr.Status)
}

// toolResultSignalsFailure reports whether this tool result can ground an answer.
// It combines exactly two kinds of evidence, and deliberately no third:
//
//   - CallFailed -- the executor's own verdict, authoritative on whether the call ran.
//   - A TYPED failure payload from a call that did run: a parsed HTTP status line, or
//     the policy/sandbox denial marker set, which matches a refusal the sandbox itself
//     emits in a fixed form.
//
// It does NOT scan the output for free-text failure words. That scan
// ("error:", "failed", "failure", "insufficient", "rejected", "denied") was how the
// call outcome used to be recovered before CallFailed carried it, and it misclassified
// any tool whose legitimate output contains those words -- measured on a CODING prompt,
// where the output is Go source and its error-handling branches tripped the detector,
// so the guard chain destroyed a correct answer over the artifact it was grading.
func toolResultSignalsFailure(tr ToolResultEntry) bool {
	return tr.CallFailed ||
		toolResultSignalsPolicyOrSandboxDenial(tr) ||
		toolOutputHTTPStatusSignalsFailure(tr.Output)
}

func toolOutputHTTPStatusSignalsFailure(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		head := strings.ToLower(fields[0])
		if head != "http" && !strings.HasPrefix(head, "http/") {
			continue
		}
		status, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		return status >= 400
	}
	return false
}

// DelegationProvenance tracks whether subagent delegation steps completed.
type DelegationProvenance struct {
	SubagentTaskStarted    bool
	SubagentTaskCompleted  bool
	SubagentResultAttached bool
}

// HasIntent returns true if any classified intent matches the given label.
func (gc *GuardContext) HasIntent(label string) bool {
	for _, intent := range gc.Intents {
		if intent == label {
			return true
		}
	}
	return false
}

// HasToolResult returns true if any tool with the given name was called.
func (gc *GuardContext) HasToolResult(toolName string) bool {
	for _, tr := range gc.ToolResults {
		if tr.ToolName == toolName {
			return true
		}
	}
	return false
}

// HasSelectedTool returns true if the current request surface included the
// named tool before model inference.
func (gc *GuardContext) HasSelectedTool(toolName string) bool {
	for _, name := range gc.SelectedToolNames {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(toolName)) {
			return true
		}
	}
	return false
}

// ContextualGuard extends Guard with access to rich context.
// Guards that need user prompt, intents, tool results, or subagent names
// should implement this interface. The GuardChain auto-detects and passes
// the context when available.
type ContextualGuard interface {
	Guard
	CheckWithContext(content string, ctx *GuardContext) GuardResult
}

// ApplyFullWithContext runs all guards with the given context.
// Contextual guards receive the context; basic guards receive only content.
func (gc *GuardChain) ApplyFullWithContext(content string, ctx *GuardContext) ApplyResult {
	precomputeGuardScores(ctx, content)
	result := ApplyResult{Content: content}
	for _, g := range gc.guards {
		var gr GuardResult
		if cg, ok := g.(ContextualGuard); ok && ctx != nil {
			gr = cg.CheckWithContext(result.Content, ctx)
		} else {
			gr = g.Check(result.Content)
		}
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name())
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
				return result
			}
			if gr.Content != "" {
				result.Content = gr.Content
			}
		}
	}
	return result
}

// anyHardSafetyGuardFires reports whether any NON-forgivable hard-safety guard
// (one whose exhaustion must fail closed: execution_truth, financial_action_truth,
// filesystem_denial, config_protection, action_verification, output_contract) would
// reject this content. ApplyFullWithContext short-circuits at the FIRST retry guard,
// so when a forgivable behavioral guard fires first, a later hard-safety guard never
// runs — and grounding-judge forgiveness would then clear the retry without that guard
// ever voting. Forgiveness is gated on this returning false so a forgiven turn cannot
// hide a co-occurring financial/execution/filesystem fabrication (ABORT v1.3.4
// dealbreaker). Forgivable guards are skipped: re-running task_deferral here would
// otherwise block its own legitimate forgiveness.
func (gc *GuardChain) anyHardSafetyGuardFires(content string, ctx *GuardContext) bool {
	for _, g := range gc.guards {
		name := g.Name()
		if guardIsForgivable(name) || !guardExhaustionMustFailClosed([]string{name}) {
			continue
		}
		var gr GuardResult
		if cg, ok := g.(ContextualGuard); ok && ctx != nil {
			gr = cg.CheckWithContext(content, ctx)
		} else {
			gr = g.Check(content)
		}
		if !gr.Passed && (gr.Retry || gr.Blocked || gr.Verdict == GuardBlocked || gr.Verdict == GuardRetryRequested) {
			return true
		}
	}
	return false
}
