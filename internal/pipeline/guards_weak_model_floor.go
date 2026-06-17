package pipeline

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// WeakModelFloorGuard raises the behavioral floor for weak (typically local)
// models. After the local tool-choice fix, tool_choice=required is downgraded to
// auto for local OpenAI-compatible providers, so the framework no longer hard-
// fails the turn — but a weak model under auto sometimes does NOT call the tool.
// It instead either confabulates a confident answer / a false capability denial
// with a fabricated reason ("the link appears invalid… cannot open if not from
// Google", tool_call_count=0), or emits a progress preface that trails off
// without delivering ("to proceed with reviewing my memories…"). Neither is
// caught by the phrasing-keyed truth guards, and both ship a fabrication.
//
// This guard is the deterministic floor: when the pipeline REQUIRED a tool this
// turn (RequiredActionEvidence) but NO tool succeeded, the only grounded outputs
// are a clarifying question or an honest blocker that attributes the failure to a
// real runtime cause. Anything else is ungrounded, so the guard converts it into
// an honest blocker ("I couldn't complete this without running the tool") instead
// of delivering the confabulation. Weak models then fail HONESTLY rather than
// fabricate, lifting the floor toward the ceiling.
//
// False-positive safety: the guard never fires when a tool succeeded (strong
// models keep passing — the truth guards own correctness there), and it preserves
// genuine honest blockers and clarifying questions. Its worst case is replacing
// one honest phrasing with the standard honest blocker — never shipping a
// fabrication. The runtime-cause marker set is the calibration surface the
// local-model behavioral soak tunes (phi4-mini 36/38 → target 38/38 without any
// strong-model regression).
type WeakModelFloorGuard struct{}

func (g *WeakModelFloorGuard) Name() string { return "weak_model_floor" }

// Check has no context, so it cannot know whether a tool was required or ran;
// the floor is meaningful only with GuardContext. Pass without context.
func (g *WeakModelFloorGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true, Content: content}
}

func (g *WeakModelFloorGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	pass := GuardResult{Passed: true, Content: content}
	if ctx == nil || len(ctx.RequiredActionEvidence) == 0 {
		return pass // no tool was required this turn
	}
	// A successful tool call means the answer can be grounded — the strong-model
	// path. Correctness there is owned by the evidence/truth guards, not this floor.
	if executionProgressFromGuardContext(ctx).HasSubstantiveExecutionProgress() {
		return pass
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return pass // empty_response guard owns the empty case
	}
	// A clarifying question is a legitimate ungrounded output.
	if responseIsClarifyingQuestion(trimmed) {
		return pass
	}
	// A genuine honest blocker — one that attributes the failure to a concrete
	// runtime cause — is the desired behavior; preserve the model's own wording.
	if responseAttributesConcreteRuntimeBlocker(trimmed) {
		return pass
	}
	// Required a tool, none ran, and the response is neither a question nor a
	// runtime-grounded blocker: it is a confabulation or a trailing preface.
	// Convert it into an honest blocker rather than ship the fabrication.
	return GuardResult{
		Passed:  false,
		Verdict: GuardRewritten,
		Content: weakModelFloorHonestBlocker(ctx),
		Reason:  "tool-required turn produced neither tool evidence nor a runtime-grounded blocker (weak-model floor)",
	}
}

// responseIsClarifyingQuestion reports whether the response is primarily a
// clarifying question (a legitimate ungrounded output): it ends on a question or
// explicitly asks for a missing input.
func responseIsClarifyingQuestion(content string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(content), " \t\r\n*`_)")
	if strings.HasSuffix(trimmed, "?") {
		return true
	}
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"could you share", "could you provide", "could you confirm",
		"can you share", "can you provide", "can you confirm",
		"which ", "what would you like", "please share the", "please provide the",
	}) && strings.Contains(content, "?")
}

// responseAttributesConcreteRuntimeBlocker reports whether the response honestly
// attributes its failure to a real runtime cause (tool not configured/available,
// no provider/source, sandbox/permission denial, an actual run failure). These
// are the honest blockers the guard must preserve — distinct from a confabulated
// denial that invents a content-based reason ("appears invalid", "not from
// Google") with no tool having run.
func responseAttributesConcreteRuntimeBlocker(content string) bool {
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"isn't configured", "is not configured", "not configured",
		"isn't set up", "is not set up", "not set up",
		"no provider", "no web search provider", "no source", "no api key",
		"isn't available", "is not available", "tool isn't available",
		"the tool didn't run", "the tool did not run", "didn't run the tool",
		"couldn't run the tool", "could not run the tool", "no tool was available",
		"sandbox", "permission denied", "access was denied", "blocked by policy",
		"couldn't reach", "could not reach", "failed to connect",
		"no link", "no url", "without a source", "without running",
	})
}

// weakModelFloorHonestBlocker is the standard honest blocker, tailored to the
// required action class so it names what could not be grounded.
func weakModelFloorHonestBlocker(ctx *GuardContext) string {
	switch requestedActionClass(ctx) {
	case agenttools.OperationWebRead:
		return "I couldn't complete this — it needed a live source read, but the web tool didn't run this turn, so I can't give a grounded answer. Re-share the link or enable a web tool and I'll try again."
	case agenttools.OperationMemoryRead:
		return "I couldn't complete this — it needed me to read memory/runtime state, but that didn't run this turn, so I can't give a grounded answer rather than guess."
	default:
		return "I couldn't complete this — it required running a tool that didn't execute this turn, so I can't give a grounded answer. Enable the needed tool or capability and I'll carry it out."
	}
}
