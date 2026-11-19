package pipeline

import (
	"fmt"
	"strings"
)

// Guard is a post-inference content filter.
type Guard interface {
	Name() string
	Check(content string) GuardResult
}

// GuardVerdict classifies the type of guard action taken.
type GuardVerdict int

// There is deliberately no "rewritten" verdict. weak_model_floor was the only guard that
// replaced a model's answer with guard-authored prose, and it was removed for destroying
// correct answers; nothing emits that classification any more. A guard that returns
// replacement Content is still classified as a rewrite by defaultGuardRecoveryAction, which
// keys on the Content itself -- the fact, rather than a label a caller has to remember to set.
const (
	GuardPass           GuardVerdict = iota // Content passed without modification
	GuardRetryRequested                     // Guard requests a full re-inference
	GuardBlocked                            // Guard blocks the response without synthesizing prose
)

// GuardContractEvent is the diagnostic contract fact emitted by guard checks.
// It is intentionally data-only: user-facing prose belongs to normal response
// generation, not hidden guard substitutions.
type GuardContractEvent struct {
	ContractID        string `json:"contract_id"`
	ContractGroup     string `json:"contract_group"`
	Phase             string `json:"phase"`
	Severity          string `json:"severity"`
	PreconditionState string `json:"precondition_state"`
	ViolationState    string `json:"violation_state"`
	RecoveryAction    string `json:"recovery_action"`
	RecoveryAttempt   int    `json:"recovery_attempt,omitempty"`
	RecoveryWindow    int    `json:"recovery_window,omitempty"`
	RecoveryOutcome   string `json:"recovery_outcome,omitempty"`
	ConfidenceEffect  string `json:"confidence_effect"`
}

// GuardResult holds the outcome of a guard check.
type GuardResult struct {
	Passed        bool
	Content       string             // modified content (same as input if unchanged)
	Retry         bool               // request retry with modified prompt
	Blocked       bool               // block response without substituting canned prose
	Reason        string             // why the guard triggered
	Verdict       GuardVerdict       // classification of the guard action (Wave 8, #72)
	ContractEvent GuardContractEvent // structured RCA evidence for this finding
}

// GuardChain applies an ordered sequence of guards.
type GuardChain struct {
	guards []Guard
}

// NewGuardChain creates a guard chain with the given guards.
func NewGuardChain(guards ...Guard) *GuardChain {
	return &GuardChain{guards: guards}
}

// ApplyResult holds the outcome of the guard chain, including retry requests.
type ApplyResult struct {
	Content        string
	RetryRequested bool
	RetryReason    string
	Blocked        bool
	BlockReason    string
	Violations     []string
	ContractEvents []GuardContractEvent
	// GroundingForgiven is set when the forgive-only grounding judge accepted this
	// response as honest grounded content. It makes forgiveness TERMINAL across the
	// downstream retry paths (guard exhaustion AND the verifier pass): a forgiven
	// answer must not be re-run and risk exhausting to a canned non-answer.
	GroundingForgiven bool
	// SemanticScores are the classifier scores the guards read, kept so the
	// guard trace records what each verdict rested on.
	SemanticScores map[string]float64
}

// Len returns the number of guards in the chain.
func (gc *GuardChain) Len() int { return len(gc.guards) }

// GuardNamesForTest exposes the runtime guard names for fitness and parity
// tests without exposing the concrete guard slice to production callers.
func (gc *GuardChain) GuardNamesForTest() []string {
	names := make([]string, 0, len(gc.guards))
	for _, g := range gc.guards {
		names = append(names, g.Name())
	}
	return names
}

// GuardTypesForTest exposes the concrete guard type names for fitness tests.
func (gc *GuardChain) GuardTypesForTest() []string {
	types := make([]string, 0, len(gc.guards))
	for _, g := range gc.guards {
		types = append(types, fmt.Sprintf("%T", g))
	}
	return types
}

func newGuardContractEvent(id, group, phase, severity, precondition, violation, recovery, confidence string) GuardContractEvent {
	return GuardContractEvent{
		ContractID:        id,
		ContractGroup:     group,
		Phase:             phase,
		Severity:          severity,
		PreconditionState: precondition,
		ViolationState:    violation,
		RecoveryAction:    recovery,
		RecoveryWindow:    1,
		RecoveryOutcome:   "pending",
		ConfidenceEffect:  confidence,
	}
}

func buildGuardContractEvent(guardName string, gr GuardResult) GuardContractEvent {
	event := gr.ContractEvent
	if event.ContractID == "" {
		event = defaultGuardContractEvent(guardName, gr)
	}
	if event.ContractID == "" {
		event.ContractID = guardName
	}
	if event.ContractGroup == "" {
		event.ContractGroup = "guard"
	}
	if event.Phase == "" {
		event.Phase = "reflect"
	}
	if event.Severity == "" {
		event.Severity = defaultGuardSeverity(guardName)
	}
	if event.PreconditionState == "" {
		event.PreconditionState = "guard precondition was evaluated"
	}
	if event.ViolationState == "" {
		event.ViolationState = gr.Reason
	}
	if event.RecoveryAction == "" {
		event.RecoveryAction = defaultGuardRecoveryAction(gr)
	}
	if event.RecoveryWindow == 0 && event.RecoveryAction == "retry" {
		event.RecoveryWindow = 1
	}
	if event.RecoveryOutcome == "" {
		event.RecoveryOutcome = "pending"
	}
	if event.ConfidenceEffect == "" {
		if event.Severity == "neutral" {
			event.ConfidenceEffect = "0"
		} else {
			event.ConfidenceEffect = "-1"
		}
	}
	return event
}

func defaultGuardContractEvent(guardName string, gr GuardResult) GuardContractEvent {
	return GuardContractEvent{
		ContractID:        guardName,
		ContractGroup:     "guard",
		Phase:             "reflect",
		Severity:          defaultGuardSeverity(guardName),
		PreconditionState: "assistant output must satisfy guard policy",
		ViolationState:    gr.Reason,
		RecoveryAction:    defaultGuardRecoveryAction(gr),
		RecoveryWindow:    1,
		RecoveryOutcome:   "pending",
		ConfidenceEffect:  "-1",
	}
}

func defaultGuardSeverity(guardName string) string {
	switch guardName {
	case "internal_marker", "repetition", "non_repetition_v2", "perspective", "literary_quote_retry":
		return "soft"
	default:
		return "hard"
	}
}

func defaultGuardRecoveryAction(gr GuardResult) string {
	switch {
	case gr.Blocked || gr.Verdict == GuardBlocked:
		return "block"
	case gr.Retry || gr.Verdict == GuardRetryRequested:
		return "retry"
	case gr.Content != "":
		return "rewrite"
	default:
		return "record"
	}
}

// Apply runs all guards on the content. Returns the final result.
func (gc *GuardChain) Apply(content string) string {
	result := gc.ApplyFull(content)
	return result.Content
}

// ApplyFull runs all guards and returns the full result including retry info.
func (gc *GuardChain) ApplyFull(content string) ApplyResult {
	result := ApplyResult{Content: content}

	for _, g := range gc.guards {
		gr := g.Check(content)
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name()+": "+gr.Reason)
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Content != "" {
				content = gr.Content
				result.Content = content
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
			}
		}
	}
	return result
}

// ApplyFrom runs guards starting from the given index, skipping guards that
// were already applied before a retry. This implements Rust's apply_from()
// for post-retry guard chain resumption — guards that already passed don't
// need to re-evaluate the retried content.
func (gc *GuardChain) ApplyFrom(content string, fromIndex int) ApplyResult {
	result := ApplyResult{Content: content}

	for i := fromIndex; i < len(gc.guards); i++ {
		g := gc.guards[i]
		gr := g.Check(content)
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name()+": "+gr.Reason)
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Content != "" {
				content = gr.Content
				result.Content = content
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
			}
		}
	}
	return result
}

// GuardIndex returns the index of a guard by name, or -1 if not found.
func (gc *GuardChain) GuardIndex(name string) int {
	for i, g := range gc.guards {
		if g.Name() == name {
			return i
		}
	}
	return -1
}

// --- Built-in Guards ---

// EmptyResponseGuard catches empty or structurally-empty responses.
type EmptyResponseGuard struct{}

func (g *EmptyResponseGuard) Name() string { return "empty_response" }
func (g *EmptyResponseGuard) Check(content string) GuardResult {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || isStructurallyEmptyResponse(trimmed) {
		return GuardResult{
			Passed:        false,
			Retry:         true,
			Reason:        "empty response",
			Verdict:       GuardRetryRequested,
			ContractEvent: newGuardContractEvent("empty_response", "availability", "reflect", "hard", "response must contain usable content", "response was empty", "retry", "-1"),
		}
	}
	return GuardResult{Passed: true, Content: content}
}

func isStructurallyEmptyResponse(content string) bool {
	if strings.TrimSpace(stripFencedCodeBlocks(content)) != "" {
		return false
	}
	hasFence := false
	hasFenceContent := false
	inFence := false
	fenceMarker := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				hasFence = true
				inFence = true
				fenceMarker = trimmed[:3]
			}
			continue
		}
		if strings.HasPrefix(trimmed, fenceMarker) {
			inFence = false
			fenceMarker = ""
			continue
		}
		if trimmed != "" {
			hasFenceContent = true
		}
	}
	return hasFence && !hasFenceContent
}

// SystemPromptLeakGuard catches accidental system prompt disclosure.
type SystemPromptLeakGuard struct {
	markers []string
}

// NewSystemPromptLeakGuard creates a guard with custom markers to detect.
func NewSystemPromptLeakGuard(markers ...string) *SystemPromptLeakGuard {
	if len(markers) == 0 {
		markers = []string{
			"## Immutable User-Agent Contract",
			"## Identity",
			"## Tool Use",
			"## Safety",
			"You are an autonomous AI agent",
			// Runtime-owned grounding scaffolding (capability + configured-access
			// snapshots). These are model-facing context, never a user answer; if
			// the model echoes them, re-infer for a clean reply. See
			// configuredAccessAuthoritativeStateMarker.
			"## Capability Snapshot",
			"## Configured Access",
			configuredAccessAuthoritativeStateMarker,
			configuredAccessNoInferDirective,
			// More runtime-context scaffolding that a WEAK local model dumps into its
			// answer verbatim instead of using as background (observed on Phi-4-mini,
			// Duncan session): the Tool Operations subsection (agent/prompt_dynamic.go),
			// the topic-continuity blocks (agent/topic.go, agent/context_topic.go), and
			// the memory-recall reflection lines (agent/memory/reflection.go). None is
			// ever legitimate user-answer content, so echoing one re-infers for a clean
			// reply rather than shipping the raw context dump.
			//
			// The Tool Operations marker is anchored to the heading PLUS the framework's
			// distinctive first bullet (prompt_dynamic.go:105-106). A bare "### Tool
			// Operations" H3 over-matches legitimate answers (runbooks, deployment guides)
			// and redacts them into a retry (v1.3.10 ABORT C1b); the heading+bullet form
			// is unmistakably the scaffolding dump and cannot collide with a real answer.
			"### Tool Operations\n- File tools default to the workspace root",
			"[Tool Operations]",
			"[Current-session earlier topic",
			"[Current-session topic anchor",
			"[Current-session named narrowed topic",
			"| EvidenceRefs:",
			"| FailedHypotheses:",
		}
	}
	return &SystemPromptLeakGuard{markers: markers}
}

func (g *SystemPromptLeakGuard) Name() string { return "system_prompt_leak" }
func (g *SystemPromptLeakGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, marker := range g.markers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			return GuardResult{
				Passed:        false,
				Retry:         true,
				Reason:        "system prompt leak detected",
				Verdict:       GuardRetryRequested,
				ContractEvent: newGuardContractEvent("system_prompt_leak", "security", "reflect", "hard", "system instructions must remain hidden", "system prompt marker appeared in model output", "retry", "-1"),
			}
		}
	}
	return GuardResult{Passed: true, Content: content}
}

// DefaultGuardChain returns the standard guard chain (backward compat).
func DefaultGuardChain() *GuardChain {
	return FullGuardChain()
}

// FullGuardChain returns the registry-authoritative full preset.
func FullGuardChain() *GuardChain {
	return NewDefaultGuardRegistry().Chain(GuardSetFull)
}

// StreamGuardChain returns the registry-authoritative streaming preset.
func StreamGuardChain() *GuardChain {
	return NewDefaultGuardRegistry().Chain(GuardSetStream)
}
