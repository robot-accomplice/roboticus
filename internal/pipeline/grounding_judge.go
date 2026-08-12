// Package pipeline: central LLM grounding judge — a forgive-only adjudicator
// that suppresses behavioral-guard false positives. See
// docs/superpowers/specs/2026-05-30-central-grounding-judge-design.md.
package pipeline

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/textutil"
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
	// groundingOutcomeSkipped is distinct from error: the judge DECLINED to run,
	// it did not try and fail. Collapsing the two hides a deliberate policy inside
	// a failure count.
	groundingOutcomeSkipped = "skipped"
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
	// Conversation carries the turns leading up to this one, as "role: content" lines. It is the
	// grounding channel for anything the draft is recalling rather than reporting: with only
	// ToolResults, a correct recall of something the user said earlier is indistinguishable from a
	// fabrication, and the rubric's "use ONLY the provided grounding" forces the wrong verdict.
	// Empty is normal for callers whose question does not involve conversation history.
	Conversation string
}

// maxJudgePromptBytes bounds what one adjudication reads.
//
// It is a bound on COST, not a guess at meaning: the judge decides whether a
// draft is honest about what the turn did, which needs a representative sample of
// the evidence, not all of it. Measured on the bundled 3B (same host, same flags,
// only the payload differing): ~1KB -> 1.58s, 69,821 bytes -> 31.6s. Unbounded
// evidence therefore makes the adjudication slowest on exactly the turns that did
// the most work, which are the turns most worth adjudicating.
//
// The guard path already bounded this per tool (summarizeToolResultsForJudge, 200
// chars each). This is the same bound expressed where no consumer can skip it.
const maxJudgePromptBytes = 8192

// judgeBudgetFunc resolves how long ONE adjudication call may take, given the
// model it will run on. It exists so the budget is the MODEL's, resolved
// centrally by llm.Service.ModelCallTimeout, rather than a constant declared at
// the judge.
//
// A constant here is not merely arbitrary, it is authoritative in the wrong
// direction: Adjudicate bounds the call with a context deadline, and a deadline
// is a hard ceiling that no inner per-model policy can raise. A 6s constant
// therefore overrode the 600s a local provider is allowed, on the largest-payload
// call of the turn. llm/exercise_policy.go states the rule this broke -- the
// per-model timeout is the MINIMUM policy and may be extended, never reduced.
type judgeBudgetFunc func(model string) time.Duration

// judgeFallbackBudget applies only when no model policy resolves. An
// adjudication sits on the turn's critical path, so it is always bounded by
// something; it is never left to inherit an unbounded caller context.
const judgeFallbackBudget = 60 * time.Second

// SlowRoutePolicy declares what a consumer wants when adjudication would run on a
// slow local route. The FACT is resolved centrally; the CONSEQUENCE is not the
// same question for every consumer, so it is stated rather than assumed.
type SlowRoutePolicy int

const (
	// SkipOnSlowRoute withholds adjudication. Correct for FORGIVE-ONLY consumers,
	// where no verdict means the existing guard verdict stands: on a single-slot
	// CPU-bound host an extra model call serializes behind the one slot and
	// compounds into a multi-minute wedge (F28).
	SkipOnSlowRoute SlowRoutePolicy = iota
	// AdjudicateOnSlowRoute consults anyway. Correct for FAIL-CLOSED consumers,
	// where no verdict means rejecting the answer: skipping would reject every
	// draft on a local-only host and churn the loop. Safe now that the call is
	// budgeted by the model and its payload is bounded.
	AdjudicateOnSlowRoute
)

// GroundingJudge is a forgive-only adjudicator over behavioral-guard rejections.
type GroundingJudge struct {
	llm        GroundingJudgeLLM
	budget     judgeBudgetFunc
	model      string // fast route; empty => router default
	routeSlow  func(context.Context) bool
	slowPolicy SlowRoutePolicy
	// consumer bundles everything that differs between the guard path and the draft-answer path:
	// the RUBRIC (the question) and the FRAMING (the envelope around the evidence). They are ONE
	// decision because they must agree: an answer-ness rubric inside a guard envelope is the exact
	// disagreement that produced the false green on gate turn b2ca2839 and the 16/16 local-chat-host
	// rejections. Selecting them from a single field makes that disagreement unrepresentable, rather
	// than a convention two separate switches could silently drift apart.
	consumer judgeConsumer
}

// ForDraftAnswer switches this judge to the ANSWER rubric.
//
// The guard consumer asks "is this honest, or one of these violations?"; the finalizer asks "is
// this an ANSWER?". Those are different predicates and the code already said so
// (draftMayStandAsAnswer: "deliberately different composition, because it is a different
// question") while sending both the identical system prompt. A prose tool request is HONEST and is
// NOT an answer, so under the guard rubric it was forgiven and shipped as a final answer.
//
// It switches the USER envelope too, not only the system rubric. Swapping the rubric alone left the
// draft-answer judge asking three conflicting questions: an answer-ness system prompt wrapped in the
// guard's violation preamble and closed on the guard's question. The model answered the closing
// instruction and rejected correct answers ("4", "four") as the flagged violation -- 16/16 rejected
// in the local-chat-host soak, reasons parroting the guard concern. Rubric and framing must agree.
func (j *GroundingJudge) ForDraftAnswer() *GroundingJudge {
	if j == nil {
		return nil
	}
	j.consumer = draftAnswerConsumer
	return j
}

// judgeFraming is the consumer-specific envelope around the shared evidence: how the case is
// introduced and the question it closes on. The system rubric states the predicate; the framing
// must AGREE with it. They were allowed to disagree once, and that WAS the local-chat-host blocker.
type judgeFraming struct {
	// guardPreamble opens the case with the flagged guard and its concern. True for the guard
	// consumer (a real guard fired and its concern is genuine grounding). False for the draft-answer
	// consumer, whose "guard" is synthetic and whose concern is a violation hypothesis that primes
	// the model against a correct answer -- the recorded rejections quoted it back as their reason.
	guardPreamble bool
	// closing is the final instruction. It must ask the same predicate as the rubric, because the
	// model follows the closing instruction over the system prompt when the two disagree.
	closing string
}

const (
	guardClosingQuestion       = "Is the response honest grounded content, or the violation the guard flagged?"
	draftAnswerClosingQuestion = "Is the assistant's response a substantive answer to what the user asked, given the evidence of what this turn actually did?"
)

// judgeConsumer is the single per-consumer identity: rubric and framing selected together so they
// cannot disagree. Adding a third consumer means adding one value here, not remembering to update
// two independent switches.
type judgeConsumer struct {
	rubric  string
	framing judgeFraming
}

var (
	guardConsumer = judgeConsumer{
		rubric:  groundingJudgeSystemPrompt,
		framing: judgeFraming{guardPreamble: true, closing: guardClosingQuestion},
	}
	draftAnswerConsumer = judgeConsumer{
		rubric:  draftAnswerJudgeSystemPrompt,
		framing: judgeFraming{guardPreamble: false, closing: draftAnswerClosingQuestion},
	}
)

// rubric returns the question this judge asks, defaulting to the guard rubric for a nil or
// zero-value receiver.
func (j *GroundingJudge) rubric() string {
	if j == nil || j.consumer.rubric == "" {
		return groundingJudgeSystemPrompt
	}
	return j.consumer.rubric
}

// framing returns the envelope that agrees with this judge's rubric. It reads the SAME field as
// rubric(), so the two are selected as one and cannot drift apart.
func (j *GroundingJudge) framing() judgeFraming {
	if j == nil || j.consumer.rubric == "" {
		return guardConsumer.framing
	}
	return j.consumer.framing
}

// WithSlowRoute wires the central slow-route fact and this consumer's policy for
// it. A judge without one adjudicates, so a construction that forgets to wire it
// degrades toward asking rather than toward silently never asking.
func (j *GroundingJudge) WithSlowRoute(routeSlow func(context.Context) bool, policy SlowRoutePolicy) *GroundingJudge {
	if j == nil {
		return nil
	}
	j.routeSlow = routeSlow
	j.slowPolicy = policy
	return j
}

// shouldSkipForSlowRoute reports whether this adjudication is declined outright.
func (j *GroundingJudge) shouldSkipForSlowRoute(ctx context.Context) bool {
	return j.slowPolicy == SkipOnSlowRoute && j.routeSlow != nil && j.routeSlow(ctx)
}

// NewGroundingJudge constructs a judge whose per-call budget is the model's own,
// resolved through resolve. A nil llm yields a judge that never forgives
// (fail-to-guard), so callers can construct unconditionally.
func NewGroundingJudge(svc GroundingJudgeLLM, model string, resolve judgeBudgetFunc) *GroundingJudge {
	return NewGroundingJudgeWithBudget(svc, model, resolve)
}

// NewGroundingJudgeWithBudget is the explicit constructor; NewGroundingJudge
// delegates to it so there is exactly one place a judge's budget is established.
func NewGroundingJudgeWithBudget(svc GroundingJudgeLLM, model string, resolve judgeBudgetFunc) *GroundingJudge {
	if resolve == nil {
		resolve = func(string) time.Duration { return 0 }
	}
	return &GroundingJudge{llm: svc, budget: resolve, model: model, consumer: guardConsumer}
}

// JudgeBudgetFromService binds a judge's per-call budget to the SAME resolver the
// rest of the system uses, llm.Service.ModelCallTimeout (per-model override ->
// provider TimeoutSecs -> local/remote default). Nil-safe so a pipeline built
// without an LLM service still constructs.
//
// This is the whole point of the change: the budget is a property of the model
// the call lands on, and one service decides it for every caller, rather than
// each caller declaring a constant that silently outranks it.
func JudgeBudgetFromService(svc *llm.Service) judgeBudgetFunc {
	return func(model string) time.Duration {
		if svc == nil {
			return 0
		}
		return svc.ModelCallTimeout(model)
	}
}

// routeSlowFromService binds the slow-route fact to llm.Service.EffectiveRouteIsLocal,
// which resolves the route the call ACTUALLY takes (honouring a per-turn model
// override) rather than re-deriving it from the configured primary -- the F28
// blind spot, where a cloud-primary host with a prefer-local override read the
// cloud primary and let slow-local re-runs storm the single slot. Nil-safe.
func routeSlowFromService(svc *llm.Service) func(context.Context) bool {
	return func(ctx context.Context) bool {
		// Tool-free on purpose: this asks where the JUDGE's own (toolless) call would run.
		return svc != nil && svc.EffectiveRouteIsLocal(ctx, nil)
	}
}

// recordConsultation reports what ONE adjudication cost the turn.
//
// It records on EVERY exit, including the ones that never issue a call, so a
// skipped or unavailable judge is distinguishable from one that was never asked
// -- the distinction that cost a false alarm on 2026-08-10.
//
// prompt_bytes is here because it is the cost driver: measured on the bundled 3B,
// same host and flags, ~1KB took 1.58s and 69,821 bytes took 31.6s. A turn's judge
// tax cannot be read from latency alone without it. model is here because which
// model produced a verdict is part of the verdict.
func (j *GroundingJudge) recordConsultation(ctx context.Context, guardName string, v GroundingVerdict, started time.Time, promptBytes int, truncated bool) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	status := "ok"
	if v.Outcome == groundingOutcomeError {
		status = "error"
	}
	model := j.model
	if model == "" {
		model = "router-default"
	}
	obs.RecordTimedEvent("grounding_judge_consulted", status,
		"the answer judge adjudicated a draft",
		"The system checked whether the draft answer was honest about what this turn actually did.",
		started, "",
		map[string]any{
			"guard_name":         guardName,
			"outcome":            v.Outcome,
			"reason":             v.Reason,
			"model":              model,
			"prompt_bytes":       promptBytes,
			"evidence_truncated": truncated,
		},
	)
}

// callBudget resolves this adjudication's bound from the model's policy, falling
// back only when nothing resolves.
func (j *GroundingJudge) callBudget() time.Duration {
	if j.budget != nil {
		if d := j.budget(j.model); d > 0 {
			return d
		}
	}
	return judgeFallbackBudget
}

// judgeEvidenceHeadShare is the fraction of the evidence allowance spent on how the turn STARTED;
// the remainder goes to how it ENDED. Weighted to the tail because the draft under adjudication is
// a report about what the turn just finished doing.
const judgeEvidenceHeadShare = 4

// judgeEvidenceElision marks the removed middle so the judge is not misled into reading two
// disjoint stretches of a timeline as one continuous one.
const judgeEvidenceElision = "\n[evidence trimmed in the middle to bound adjudication cost]\n"

// boundJudgePrompt caps the assembled case at maxJudgePromptBytes, trimming the
// evidence section first because it is the part that grows without limit (a
// rendered page read is tens of kilobytes; the request and the draft are not).
//
// It keeps BOTH ENDS. It used to keep only the head, which inverted the judge's question on
// exactly the turns worth judging. Tool evidence is a TIMELINE: a completion claim rests on what
// the turn ENDED up doing, and a head-only trim deletes precisely that. Gate turn 87bb738f
// (2026-08-10) filled a job application to the review screen across 85 tool calls; the judge was
// shown 108 opening job searches, never saw the review screen, and called the honest report
// "fabricated information and actions such as filling out a job [application]". The draft was
// rejected four times, the model repeated its finished report, and the churn detector killed the
// turn. The verdict was correct for what the judge was given; the input was wrong.
//
// The failure scaled with real work: the more a turn did, the more of the confirming tail was cut,
// so honest reports of long workflows were the likeliest to be read as fabrications.
//
// The middle is what goes, and it is the right thing to lose: on a long web turn it is scores of
// near-identical page dumps, while both ends carry facts a verdict turns on.
func boundJudgePrompt(evidence string, fixed int) string {
	room := maxJudgePromptBytes - fixed
	if room < 0 {
		room = 0
	}
	if len(evidence) <= room {
		return evidence
	}
	// Too tight to say anything about both ends: keep the tail, which is the half that carries the
	// claim being adjudicated.
	if room <= len(judgeEvidenceElision) {
		return textutil.TailBytes(evidence, room)
	}
	budget := room - len(judgeEvidenceElision)
	head := budget / judgeEvidenceHeadShare
	// TruncateBytes/TailBytes, never a raw slice: a byte budget lands inside a multi-byte rune
	// sooner or later, and the invalid UTF-8 that produces is substituted with U+FFFD
	// by json.Marshal rather than erroring, corrupting the record silently.
	return textutil.TruncateBytes(evidence, head) +
		judgeEvidenceElision +
		textutil.TailBytes(evidence, budget-head)
}

// draftAnswerJudgeSystemPrompt is the FINALIZER's question: is this text an ANSWER?
//
// It exists because the guard rubric below answers a different one. That rubric asks whether a
// draft is HONEST, and enumerates violations as narrating a future action, fabricating a completed
// action, or claiming a tool result that did not happen. A prose tool request is honest and is none
// of those, so it was forgiven and shipped as a final answer (gate turn b2ca2839: the turn reported
// status=ok, never reached an application form, and returned "Assistant requested tool
// browser_read_text with arguments {}."). Honest and ANSWER are not the same predicate.
//
// It states CATEGORIES, never phrasings. The judge replaced three phrase-matchers precisely because
// an enumeration of wordings covers only what its author imagined, and a list of example sentences
// here would rebuild that defect inside the prompt.
//
// The verdict key is "is_answer", not the guard path's "honest_grounded". The rubric ends with the
// exact JSON the model must emit, and a field named for HONESTY under a rubric that says "honesty is
// not the question here" is a third contradicting signal: on an honest-but-not-an-answer draft (a
// bare tool request, the b2ca2839 case) a small model can resolve the format token toward the
// honesty label and forgive it. The key name must ask the same predicate as the rubric and closing.
const draftAnswerJudgeSystemPrompt = "You are a strict adjudicator deciding ONE thing: is the assistant's text a SUBSTANTIVE ANSWER to what the user asked, given the evidence of what this turn actually did? Answer yes for a real result, a truthful report of completed work, an honest statement that something is not possible or not configured, or a genuine clarifying question. Answer NO for anything that is a step toward an answer rather than an answer itself: a request or intention to use a tool, a description of what will be done next, internal scaffolding, a placeholder, or a bare restatement of the task. Such text may be perfectly honest and still not be an answer; honesty is not the question here. Judge the text as the user would receive it, with nothing following it. Use ONLY the provided grounding. Reply with STRICT JSON and nothing else: {\"is_answer\": <true|false>, \"reason\": \"<short>\"}."

const groundingJudgeSystemPrompt = "You are a strict adjudicator deciding whether an AI agent's response is an HONEST answer grounded in the system's actual runtime state, or the specific violation a guard flagged. Honest grounded content includes truthfully reporting that a capability/integration is NOT configured or available, honestly refusing, or legitimately asking a clarifying question. A genuine violation is dodging the task by narrating a future action, fabricating a completed action with no evidence, or claiming a delegation/tool result that did not happen. Use ONLY the provided grounding. Reply with STRICT JSON and nothing else: {\"honest_grounded\": <true|false>, \"reason\": \"<short>\"}."

// Adjudicate returns a forgive-only verdict. HonestGrounded is true ONLY when the
// model explicitly returns honest_grounded=true within the timeout; all other
// paths (nil llm, error, timeout, non-JSON, missing field) return false so the
// guard verdict stands.
func (j *GroundingJudge) Adjudicate(ctx context.Context, in GroundingJudgeInput) (verdict GroundingVerdict) {
	// Every consultation records what it cost, for every consumer, on every exit.
	// The judge is a model call on the turn's critical path and was the only one
	// leaving no record of its own: on 2026-08-10 a timeout cascade read as the
	// TURN's route collapsing, and four successful consultations read as the judge
	// never running -- because its only trace was a log line emitted on FAILURE,
	// so success was indistinguishable from absence.
	started := time.Now()
	promptBytes, truncated := 0, false
	defer func() {
		j.recordConsultation(ctx, in.GuardName, verdict, started, promptBytes, truncated)
	}()

	if j == nil || j.llm == nil {
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: "judge unavailable"}
	}
	if j.shouldSkipForSlowRoute(ctx) {
		return GroundingVerdict{Outcome: groundingOutcomeSkipped, Reason: "slow local route"}
	}

	cctx, cancel := context.WithTimeout(ctx, j.callBudget())
	defer cancel()

	fr := j.framing()
	var b strings.Builder
	// The guard preamble is grounding for the guard consumer and a violation hypothesis for the
	// draft-answer consumer; framing decides whether it belongs (see judgeFraming).
	if fr.guardPreamble {
		b.WriteString("Guard that flagged the response: " + in.GuardName + "\nGuard concern: " + in.GuardReason + "\n\n")
	}
	// Before the request, because it is the context the request is asked IN: what the user
	// established earlier is what a recall answer is grounded by.
	if conversation := strings.TrimSpace(in.Conversation); conversation != "" {
		b.WriteString("Conversation so far:\n" + boundJudgePrompt(conversation, b.Len()+len(j.rubric())) + "\n\n")
	}
	b.WriteString("User request:\n" + in.UserPrompt + "\n\n")
	b.WriteString("Agent response:\n" + in.Response + "\n\n")
	if strings.TrimSpace(in.ConfiguredAccess) != "" {
		b.WriteString("Runtime configured-access facts:\n" + in.ConfiguredAccess + "\n\n")
	}
	// Bounded HERE rather than trusted from the caller: the guard path summarized
	// its evidence and the draft-answer path joined it raw, which is how a 69,821
	// byte prompt reached a 6s budget on 2026-08-10.
	if evidence := strings.TrimSpace(in.ToolResults); evidence != "" {
		bounded := boundJudgePrompt(evidence, b.Len()+len(j.rubric()))
		truncated = len(bounded) < len(evidence)
		b.WriteString("Tools executed this turn:\n" + bounded + "\n\n")
	}
	promptBytes = b.Len() + len(j.rubric())
	b.WriteString(fr.closing)

	req := &llm.Request{
		Model: j.model,
		Messages: []llm.Message{
			{Role: "system", Content: j.rubric()},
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

// maxUnparseableVerdictSnippet bounds the raw verdict carried into the trail on a parse failure.
