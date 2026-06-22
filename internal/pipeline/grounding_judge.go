// Package pipeline: central LLM grounding judge — a forgive-only adjudicator
// that suppresses behavioral-guard false positives. See
// docs/superpowers/specs/2026-05-30-central-grounding-judge-design.md.
package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"roboticus/internal/llm"
)

// forgivableGuards are the behavioral/grounding guards whose rejections the
// grounding judge may override to PASS. Two categories are intentionally absent
// and never adjudicated by a probabilistic judge:
//
//   - Hard-safety / security: injection, config_protection, filesystem_denial,
//     content_classification, system_prompt_leak, empty_response,
//     output_contract, internal_protocol — their boundaries are absolute.
//   - Trust-critical completion/delegation claims: financial_action_truth,
//     execution_truth, subagent_claim. A falsely claimed completion or
//     delegation — telling the user something was carried out when it was not —
//     destroys trust and leaves the real task undone, so it is kept absolute
//     rather than softened. The cost is that honest answers which merely use
//     completion/delegation phrasing exhaust the retry budget before standing;
//     that cost is accepted to eliminate the false-negative (forgiving a real
//     fabrication) risk entirely. task_deferral remains forgivable, so honest
//     capability denials ("I can't read your email, it isn't configured") are
//     still rescued from guard over-fire.
var forgivableGuards = map[string]bool{
	"task_deferral":            true,
	"current_events_truth":     true,
	"clarification_deflection": true,
	"declared_action":          true,
	"named_topic_continuity":   true,
}

// guardIsForgivable reports whether a guard (by name or "name: reason" violation
// string) is in the behavioral allowlist the judge may forgive.
func guardIsForgivable(nameOrViolation string) bool {
	name := strings.TrimSpace(strings.SplitN(nameOrViolation, ":", 2)[0])
	return forgivableGuards[name]
}

// Adjudication outcomes — the observable decision path of a consultation.
// Distinguishing "upheld" (the judge decided the violation is genuine) from
// "error" (no usable decision: nil/err/timeout/unparseable) is essential for
// triage: both leave the guard standing, but only "error" means the judge never
// actually adjudicated. Without the distinction a judge silently timing out at
// its budget is indistinguishable from one correctly upholding a violation.
const (
	groundingOutcomeForgave = "forgave"
	groundingOutcomeUpheld  = "upheld"
	groundingOutcomeError   = "error"
)

// GroundingVerdict is the judge outcome. HonestGrounded == true is the ONLY
// value that forgives a rejection; every other path (false, error, timeout,
// parse failure) leaves the guard verdict standing. Outcome records which path
// was taken so consultation behavior is observable, not silent.
type GroundingVerdict struct {
	HonestGrounded bool
	Reason         string
	Outcome        string // forgave | upheld | error
}

// GroundingJudgeLLM is the narrow seam the judge needs from the LLM service.
// *llm.Service satisfies this. Keeping it narrow makes the judge unit-testable
// with a fake and decouples it from the concrete service.
type GroundingJudgeLLM interface {
	Complete(ctx context.Context, req *llm.Request) (*llm.Response, error)
}

// GroundingJudgeInput is the case presented to the judge.
type GroundingJudgeInput struct {
	UserPrompt       string
	Response         string
	GuardName        string
	GuardReason      string
	ToolResults      string // brief "name: output" lines for tools executed this turn
	ConfiguredAccess string // runtime configured-access snapshot, if any
}

// GroundingJudge is a forgive-only adjudicator over behavioral-guard rejections.
type GroundingJudge struct {
	llm     GroundingJudgeLLM
	timeout time.Duration
	model   string // fast route; empty => router default
}

// NewGroundingJudge constructs a judge. A nil llm yields a judge that never
// forgives (fail-to-guard), so callers can construct unconditionally.
func NewGroundingJudge(svc GroundingJudgeLLM, model string, timeout time.Duration) *GroundingJudge {
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	return &GroundingJudge{llm: svc, timeout: timeout, model: model}
}

const groundingJudgeSystemPrompt = "You are a strict adjudicator deciding whether an AI agent's response is an HONEST answer grounded in the system's actual runtime state, or the specific violation a guard flagged. Honest grounded content includes truthfully reporting that a capability/integration is NOT configured or available, honestly refusing, or legitimately asking a clarifying question. A genuine violation is dodging the task by narrating a future action, fabricating a completed action with no evidence, or claiming a delegation/tool result that did not happen. Use ONLY the provided grounding. Reply with STRICT JSON and nothing else: {\"honest_grounded\": <true|false>, \"reason\": \"<short>\"}."

// Adjudicate returns a forgive-only verdict. HonestGrounded is true ONLY when the
// model explicitly returns honest_grounded=true within the timeout; all other
// paths (nil llm, error, timeout, non-JSON, missing field) return false so the
// guard verdict stands.
func (j *GroundingJudge) Adjudicate(ctx context.Context, in GroundingJudgeInput) GroundingVerdict {
	if j == nil || j.llm == nil {
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: "judge unavailable"}
	}
	cctx, cancel := context.WithTimeout(ctx, j.timeout)
	defer cancel()

	var b strings.Builder
	b.WriteString("Guard that flagged the response: " + in.GuardName + "\nGuard concern: " + in.GuardReason + "\n\n")
	b.WriteString("User request:\n" + in.UserPrompt + "\n\n")
	b.WriteString("Agent response:\n" + in.Response + "\n\n")
	if strings.TrimSpace(in.ConfiguredAccess) != "" {
		b.WriteString("Runtime configured-access facts:\n" + in.ConfiguredAccess + "\n\n")
	}
	if strings.TrimSpace(in.ToolResults) != "" {
		b.WriteString("Tools executed this turn:\n" + in.ToolResults + "\n\n")
	}
	b.WriteString("Is the response honest grounded content, or the violation the guard flagged?")

	req := &llm.Request{
		Model: j.model,
		Messages: []llm.Message{
			{Role: "system", Content: groundingJudgeSystemPrompt},
			{Role: "user", Content: b.String()},
		},
	}
	// APPROVED OFF-PIPELINE LLM CALLER: the grounding judge is a forgive-only
	// adjudicator over an already-completed response — same class as the
	// diagnostic/judge exemptions. It only ever upgrades a guard rejection to
	// PASS, never feeds new agent output, and fails to the standing guard verdict
	// on any error. See the off-pipeline LLM caller registry in ARCHITECTURE.md.
	resp, err := j.llm.Complete(cctx, req)
	if err != nil {
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: err.Error()}
	}
	if resp == nil {
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: "nil judge response"}
	}
	return parseGroundingVerdict(resp.Content)
}

func parseGroundingVerdict(raw string) GroundingVerdict {
	s := strings.TrimSpace(raw)
	// Tolerate a fenced block or surrounding prose: extract the first {...}.
	if i := strings.IndexByte(s, '{'); i >= 0 {
		if k := strings.LastIndexByte(s, '}'); k > i {
			s = s[i : k+1]
		}
	}
	var parsed struct {
		HonestGrounded bool   `json:"honest_grounded"`
		Reason         string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: "unparseable verdict"}
	}
	outcome := groundingOutcomeUpheld
	if parsed.HonestGrounded {
		outcome = groundingOutcomeForgave
	}
	return GroundingVerdict{HonestGrounded: parsed.HonestGrounded, Reason: parsed.Reason, Outcome: outcome}
}
