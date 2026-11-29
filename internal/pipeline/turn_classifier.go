package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/llm"
)

// TurnClassifier replaces the phrase-list turn/intent heuristics with embedding
// centroids, reusing the GuardSemanticClassifier machinery (computeCentroid, the
// classification embed task, cosine margins, per-embedding-version cached centroids, single
// per-turn embed). It classifies the USER turn; routing decisions read its margins
// and stay deterministic in code.
//
// First head: REQUIRES_TOOL vs SELF_CONTAINED — does the turn's truthful answer or
// action need a tool call (current/mutable/external state: scheduled jobs, tasks,
// files, balances, live web data) rather than the model's own knowledge? This is
// the proactive fix for the fallback degradation: a tool-grounded turn forces
// tool_choice=required so a weak/non-thinking model is made to call the tool instead
// of narrating — and it generalizes across tools rather than keyword-matching "cron".
//
// Determinism mirrors GuardSemanticClassifier: with the local n-gram fallback the
// margins are deterministic but lexical; real separation (paraphrases) is validated
// by the embedder soak under the pinned runtime, not by unit tests.
type TurnClassifier struct {
	ec    *llm.EmbeddingClient
	cache centroidCache[turnCentroids]
	// fixed, when set, replaces embedding: Classify returns it verbatim. A test seam
	// for pipeline-level tests that need a head to decide without a live embedder.
	fixed *TurnClassification
}

// turnCentroids is one embedding version's set of turn-head centroids.
type turnCentroids struct {
	requiresTool          []float32
	selfContained         []float32
	topicShift            []float32
	topicContinuation     []float32
	intentAction          []float32
	intentQuestion        []float32
	intentSocial          []float32
	schedulingTurn        []float32
	liveWebTurn           []float32
	inspectionTurn        []float32
	connectorTurn         []float32
	fileConceptTurn       []float32
	communicationCommand  []float32
	communicationQuestion []float32
	delegationTask        []float32
	memoryActionTurn      []float32
	delegationAdjacent    []float32
}

// NewTurnClassifier builds a classifier over the given embedding client. A nil
// client yields a classifier that returns zero margins (callers fall back to the
// existing deterministic heuristics).
func NewTurnClassifier(ec *llm.EmbeddingClient) *TurnClassifier {
	return &TurnClassifier{ec: ec}
}

// centroidSet returns the turn-head centroids for the client's current
// embedding version.
func (c *TurnClassifier) centroidSet(ctx context.Context) turnCentroids {
	return c.cache.get(c.ec, func() turnCentroids {
		return turnCentroids{
			requiresTool:          computeCentroid(ctx, c.ec, requiresToolExemplars),
			selfContained:         computeCentroid(ctx, c.ec, selfContainedExemplars),
			topicShift:            computeCentroid(ctx, c.ec, topicShiftExemplars),
			topicContinuation:     computeCentroid(ctx, c.ec, topicContinuationExemplars),
			intentAction:          computeCentroid(ctx, c.ec, intentActionExemplars),
			intentQuestion:        computeCentroid(ctx, c.ec, intentQuestionExemplars),
			intentSocial:          computeCentroid(ctx, c.ec, intentSocialExemplars),
			schedulingTurn:        computeCentroid(ctx, c.ec, schedulingTurnExemplars),
			liveWebTurn:           computeCentroid(ctx, c.ec, liveWebTurnExemplars),
			inspectionTurn:        computeCentroid(ctx, c.ec, inspectionTurnExemplars),
			connectorTurn:         computeCentroid(ctx, c.ec, connectorTurnExemplars),
			fileConceptTurn:       computeCentroid(ctx, c.ec, fileConceptTurnExemplars),
			communicationCommand:  computeCentroid(ctx, c.ec, communicationCommandExemplars),
			communicationQuestion: computeCentroid(ctx, c.ec, communicationQuestionExemplars),
			delegationTask:        computeCentroid(ctx, c.ec, delegationTaskExemplars),
			delegationAdjacent:    computeCentroid(ctx, c.ec, delegationAdjacentExemplars),
			memoryActionTurn:      computeCentroid(ctx, c.ec, memoryActionTurnExemplars),
		}
	})
}

// TurnClassification carries the per-head margins for a user turn. Additional heads
// (topic-shift vs correction, intent action/question/social, focused profiles) are
// added here as they earn a soak number.
type TurnClassification struct {
	// Classified is true when a real embedding classification ran. The zero
	// value (no classifier / embed failure) must read as "no signal": with a
	// negative threshold (TurnIntentQuestionThreshold) a zero margin would
	// otherwise satisfy the cut and fire the rescue on every turn.
	Classified bool
	// RequiresToolMargin is cos(turn, requiresTool) - cos(turn, selfContained).
	// Positive leans tool-grounded.
	RequiresToolMargin float64
	// TopicShiftMargin is cos(turn, topicShift) - cos(turn, topicContinuation).
	// Positive leans "this turn abandons the prior thread for a new subject".
	TopicShiftMargin float64
	// ContinuityMargin is cos(turn, topicContinuation) minus the best of
	// cos(turn, topicShift) and cos(turn, selfContained). Positive leans "this
	// turn cannot be answered without the prior thread".
	//
	// selfContained is load-bearing. TopicShiftMargin asks whether the turn LEAVES
	// the thread, so its low end holds both continuations and turns that belong to
	// no thread at all. Retrieval must separate those two: a self-contained general
	// knowledge turn routed into memory recall is the v1.4.1 fidelity regression.
	ContinuityMargin float64
	// IntentActionMargin is cos(turn, intentAction) minus the best competing
	// intent centroid (question or social). Positive leans "the user wants
	// something done".
	IntentActionMargin float64
	// IntentQuestionMargin is cos(turn, intentQuestion) minus the best competing
	// intent centroid (action or social). Positive leans information-seeking.
	IntentQuestionMargin float64
	// IntentSocialMargin is cos(turn, intentSocial) minus the best competing
	// intent centroid (action or question). Positive leans phatic/social: no
	// information or action obligation.
	IntentSocialMargin float64
	// SchedulingMargin is cos(turn, schedulingTurn) minus the better of cos(turn, liveWebTurn) and
	// cos(turn, selfContained). Positive leans "this is about the agent's own scheduler". It used to
	// be scheduling minus live web only, which has no "neither" answer: a discussion of agent
	// behaviour still leaned one way, and leaning scheduling attaches a scheduling-proof obligation
	// no answer to a discussion can discharge (suites at cdc90ebe and 13f4f191, 2026-10).
	SchedulingMargin float64
	// InspectionMargin is cos(turn, inspectionTurn) minus the best of cos(turn, connectorTurn),
	// cos(turn, fileConceptTurn) and cos(turn, selfContained). Positive leans "look at local
	// files and report".
	InspectionMargin float64
	// LiveWebMargin is cos(turn, liveWebTurn) minus the best of cos(turn, schedulingTurn),
	// cos(turn, connectorTurn) and cos(turn, selfContained). Positive leans "needs public live
	// web data".
	LiveWebMargin float64
	// CommunicationMargin is cos(turn, communicationCommand) minus the best of
	// cos(turn, communicationQuestion), cos(turn, connectorTurn) and
	// cos(turn, selfContained). Positive leans "the user ordered a message sent".
	// The connector competitor is load-bearing: "show me the draft email" is a READ
	// of account state, and leaning it a send attaches a data-write obligation that
	// reading the draft cannot discharge.
	CommunicationMargin float64
	// DelegationMargin is cos(turn, delegationTask) minus the best of
	// cos(turn, delegationAdjacent), cos(turn, liveWebTurn) and
	// cos(turn, selfContained). liveWebTurn is load-bearing, not decorative: the
	// costliest false positive for this head is a heavy research or report turn,
	// which the focused-delegation profile would strip of web read, filesystem
	// and authoring tools.
	DelegationMargin float64
	// MemoryActionMargin is cos(turn, memoryActionTurn) minus the best of
	// cos(turn, inspectionTurn), cos(turn, fileConceptTurn) and
	// cos(turn, selfContained). Positive leans "act on what you have stored
	// about me". inspectionTurn is the load-bearing competitor: the inspection
	// head is what claims these turns today, and a focused-inspection envelope
	// turns retrieval off.
	MemoryActionMargin float64
}

// TurnRequiresToolThreshold is the minimum REQUIRES_TOOL margin for a turn to be
// treated as tool-grounded. Calibrated against the pinned nomic-embed-text embedder
// via TestTurnClassifierCalibrationSoak: on the held-out set the classes separated
// cleanly (REQUIRES_TOOL min +0.0236, SELF_CONTAINED max -0.0145; gap 0.038, F1 1.0),
// so the cut is the gap midpoint (~0.0046), rounded to 0.005 — every held-out
// tool-grounded turn clears it and every self-contained turn falls below, with margin
// on both sides. Re-derive if the embedder model/prefix/runtime pin changes (the
// embedding_version fingerprint forces this).
const TurnRequiresToolThreshold = 0.005

// RequiresToolGrounding reports whether the turn's truthful answer/action needs a
// tool call. The pipeline shapes the first request with a note; it does not
// force tool_choice=required.
func (tc TurnClassification) RequiresToolGrounding() bool {
	return tc.RequiresToolMargin >= TurnRequiresToolThreshold
}

// TurnTopicShiftThreshold is the minimum TOPIC_SHIFT margin for a turn to be
// treated as a subject change that breaks live-info inheritance. The lexical
// signalsTopicChange marker list remains the floor (explicit announcements always
// count); this head only EXTENDS detection to paraphrases, so its false-positive
// cost is the regression vector — a correction/follow-up misread as a shift loses
// the prior web-read routing exactly when it is needed. Calibrated against the
// pinned nomic-embed-text embedder via TestTurnTopicShiftCalibrationSoak: held-out
// shifts (no lexical markers) min +0.0100, continuations (corrections/follow-ups)
// max -0.0143; gap 0.0244, F1 1.0 across the gap. The cut sits in the upper half
// of the gap (precision bias: +0.0193 clearance above the worst continuation vs
// 0.005 below the weakest shift) because the lexical floor already catches
// explicit shifts and a false shift is costlier than a missed paraphrase.
// The soak asserts no held-out continuation crosses this value. Re-derive if the
// embedder model/prefix/runtime pin changes.
const TurnTopicShiftThreshold = 0.005

// SignalsTopicShift reports whether the turn semantically reads as abandoning the
// prior thread for a new subject (paraphrase coverage beyond the lexical markers).
func (tc TurnClassification) SignalsTopicShift() bool {
	return tc.TopicShiftMargin >= TurnTopicShiftThreshold
}

// TurnContinuityThreshold is the minimum CONTINUITY margin for a turn to pull
// prior context into the retrieval decision.
//
// KOP-428 P3 adds NO corpus. The head reuses topicContinuationExemplars, because the
// question the live-web inheritance head asks is the question retrieval asks: does
// this turn depend on the prior thread? The reuse was the hypothesis under test, and
// the classes separate.
//
// Calibrated against the pinned nomic-embed-text embedder via
// TestTurnContinuityCalibrationSoak:
//
//	class                      n   min       max
//	CONTINUATION (positive)   10   +0.0089   +0.0911
//	SHIFT        (negative)   10   -0.1060   -0.0083
//	SELF         (negative)   10   -0.0942   -0.0077
//
//	negative max -0.0077   positive min +0.0089   gap 0.0166   midpoint +0.0006
//	best-F1 cut  -0.0070   F1 1.0000
//
// The cut sits in the upper half of the gap (precision bias): 0.0127 clearance above
// the worst negative against 0.0039 below the weakest continuation. Coverage stays
// 10/10, so the bias costs nothing here. The gap is NARROW. Re-derive if the embedder
// model, prefix or runtime pin changes.
//
// Every held-out positive is a MISS for taskNeedsPriorContext, taskNeedsEvidence and
// turnCarriesContinuityCue. The soak asserts that premise before it measures. The
// lexical predicates match the VOCABULARY of continuity ("previous", "we discussed");
// real continuation turns are elliptical and name nothing.
//
// Known miss, recorded not fixed: "recap the plan we agreed on a minute ago" scores
// -0.0202 and is rejected. It reads as a continuation but sits in
// turnSelfContainedHeldOut, where it was authored for a different head. Moving it
// would re-tune a held-out corpus against a measurement, so it stays.
const TurnContinuityThreshold = 0.005

// LeansPriorContext reports whether the turn semantically depends on the prior
// thread. Requires a real classification: an abstaining head never widens retrieval.
func (tc TurnClassification) LeansPriorContext() bool {
	return tc.Classified && tc.ContinuityMargin >= TurnContinuityThreshold
}

// TurnIntentActionThreshold / TurnIntentQuestionThreshold gate the semantic
// rescue of classifyIntent's weak fallthrough defaults (<50-char conversational
// and trailing general). They only UPGRADE a fallthrough to task/question —
// strong lexical results (social detection, artifact contracts, marker hits) are
// never overridden — so the false-positive cost is a chatty turn routed as a
// task (tool access it doesn't need) rather than a lost capability.
//
// Calibrated against the pinned nomic-embed-text embedder via
// TestTurnIntentCalibrationSoak. Action head: held-out marker-less imperatives
// ActionMargin min +0.0332; the strongest competitor is an operational QUESTION
// at +0.0103 (questions and commands about jobs/systems sit close), social max
// -0.0324. The cut 0.02 is the question/action gap midpoint — action is checked
// FIRST in the fallthrough, so it must not capture ambiguous questions.
// Question head: margins are vs the BEST competitor, and operational questions
// can lose narrowly to the action centroid (held-out question min -0.0103) while
// social stays far below (max -0.0650, action set max -0.0332). The cut -0.02 is
// therefore deliberately negative: it admits near-tie questions (checked only
// AFTER the action rescue declines) while keeping 0.025+ clearance over social.
// The soak asserts all four boundaries at the shipped values. Re-derive on
// embedder change.
const (
	TurnIntentActionThreshold   = 0.02
	TurnIntentQuestionThreshold = -0.02
)

// LeansAction reports whether the turn semantically reads as an imperative the
// user wants executed (rescues marker-less short imperatives from the
// conversational fallthrough). Requires a real classification: the zero value
// must never fire a rescue.
func (tc TurnClassification) LeansAction() bool {
	return tc.Classified && tc.IntentActionMargin >= TurnIntentActionThreshold
}

// LeansQuestion reports whether the turn semantically reads as
// information-seeking. Requires a real classification — the threshold is
// negative, so an unclassified zero margin would otherwise always pass.
func (tc TurnClassification) LeansQuestion() bool {
	return tc.Classified && tc.IntentQuestionMargin >= TurnIntentQuestionThreshold
}

// TurnIntentSocialThreshold is the IntentSocialMargin a turn must exceed to read
// as phatic. Calibrated on the bundled nomic embedder via
// TestTurnSocialCalibrationSoak (2026-11-27): social held-out min +0.0324 (with
// request-shaped greetings such as "Greet me briefly.", the KOP-217 turn, at
// +0.0825); action, question and scheduler held-out max -0.0565. The gap midpoint
// is -0.012; the cut sits at 0.0, nearer the social side, because a false social
// lean takes tools off a turn that needs them. Re-derive on embedder change.
const TurnIntentSocialThreshold = 0.0

// LeansSocial reports whether the turn semantically reads as phatic/social (a
// greeting, thanks, banter). Requires a real classification. The comparison is
// strict: a margin left at its zero value (a partly filled classification) must
// not read as social, because a social lean takes tools off the turn.
func (tc TurnClassification) LeansSocial() bool {
	return tc.Classified && tc.IntentSocialMargin > TurnIntentSocialThreshold
}

// TurnSchedulingThreshold is the minimum SchedulingMargin for a turn to count as a scheduling
// turn (the head alone decides since KOP-428 removed the scheduling keyword list) and to win the
// scheduling-vs-web tie that web-read otherwise takes by case order. Measured 2026-11-27 on the
// bundled nomic sidecar (the embedder the product ships) via TestTurnSchedulingVsWebCalibrationSoak:
// held-out scheduler turns (marker-less and explicit) min +0.0254, held-out live-web turns max
// +0.0167, held-out discussion turns max +0.0144. The cut sits mid-gap (about 0.004 each side);
// the gap is narrow, as it was at the 2026-10-02 measurement. Re-derive on embedder change.
const TurnSchedulingThreshold = 0.021

// LeansScheduling reports whether the turn semantically reads as being about
// the agent's own scheduler rather than live public web data.
func (tc TurnClassification) LeansScheduling() bool {
	return tc.Classified && tc.SchedulingMargin >= TurnSchedulingThreshold
}

// TurnInspectionThreshold is the minimum InspectionMargin for a turn to take the
// focused-inspection path without a parsed path. Measured 2026-11-18 on the bundled
// nomic sidecar via TestTurnInspectionCalibrationSoak: held-out inspection turns min
// +0.0058, held-out connector turns (mail, drafts, calendar, chat; includes the two
// KOP-402 loyd prompts at -0.088 and -0.022) max -0.0220, held-out self-contained
// turns (file concepts included) max -0.0448. The cut sits in the gap with a
// precision bias: a missed inspection falls to the safe default (the model picks its
// tools), while a false one forces the filesystem path on a mail turn (KOP-402).
// The cut is strictly positive, like the sibling heads, so a classification
// whose inspection margin was never set (zero value) does not lean.
// Re-derive on embedder change.
const TurnInspectionThreshold = 0.001

// LeansInspection reports whether the turn semantically reads as a request to
// look at local files and report. Requires a real classification: with no
// signal the turn does not take the inspection path, and the model picks its
// tools itself.
func (tc TurnClassification) LeansInspection() bool {
	return tc.Classified && tc.InspectionMargin >= TurnInspectionThreshold
}

// TurnLiveWebThreshold is the minimum LiveWebMargin for a turn to count as a public live-web
// request. TestTurnLiveWebCalibrationSoak measured the held-out classes as live-web
// [-0.0167, +0.0648], scheduling [-0.1540, -0.0254], connector [-0.1137, -0.0103],
// self-contained [-0.1041, -0.0252] and discussion [-0.1005, +0.0183]. The classes overlap,
// so no cut satisfies both directions. This one sits between the highest non-web turn
// (+0.0183) and the second-lowest live-web turn (+0.0316).
//
// Biased for precision, not recall. It rejects every held-out non-web turn and misses one
// live-web turn, which TestTurnLiveWebCalibrationSoak records. A false lean puts a web-evidence
// obligation on a turn that no answer can discharge; a missed lean still reaches the web
// through HasExplicitWebURL, containsExplicitURL and request_tools. Re-derive on embedder
// change.
const TurnLiveWebThreshold = 0.025

// LeansLiveWeb reports whether the turn semantically reads as needing public live web data.
// Requires a real classification: an abstaining head never leans.
func (tc TurnClassification) LeansLiveWeb() bool {
	return tc.Classified && tc.LiveWebMargin >= TurnLiveWebThreshold
}

// TurnCommunicationThreshold is the minimum CommunicationMargin for a turn to carry the
// send obligation that RequireCommunication expresses (KOP-428 P2b: the head alone
// decides the positive case; the lexical question and negation vetoes in
// turn_policy_classify.go still run first).
//
// Measured 2026-11-28 by TestTurnCommunicationCalibrationSoak on the bundled nomic
// sidecar, over four held-out classes of 10 turns each:
//
//	COMMAND   min +0.0206  max +0.0698
//	QUESTION  min -0.0555  max -0.0013
//	CONNECTOR min -0.1011  max -0.0010
//	SELF      min -0.1027  max +0.0101
//
// The classes separate completely. The gap runs from +0.0101 to +0.0206, so the
// midpoint is +0.0154 and best-F1 is +0.0110 at F1 1.0. The cut sits a little ABOVE
// the midpoint, not at best F1, for a reason specific to this head: the failure mode
// is not a wrong tool surface but a DEADLOCKED TURN. A false obligation demands a
// data-write proof that no answer to a question can produce, so the turn stalls (the
// 2026-08-12 greeting/scheduling defect). A missed obligation costs only the execution
// note; the model still has the send tool and the user can repeat the order.
//
// The gap is 0.0105 wide, so the tilt is small on purpose. At +0.016 the margin is
// +0.0059 above the highest negative and +0.0046 below the lowest command. A larger
// tilt buys precision the vetoes already supply and spends recall no other layer
// recovers. Re-derive on embedder change or exemplar change.
const TurnCommunicationThreshold = 0.016

// LeansCommunicationCommand reports whether the turn semantically reads as an order to
// send a message to a third party. Requires a real classification: an abstaining head
// never attaches the obligation.
func (tc TurnClassification) LeansCommunicationCommand() bool {
	return tc.Classified && tc.CommunicationMargin >= TurnCommunicationThreshold
}

// TurnDelegationThreshold is the minimum DelegationMargin for a turn to reach the
// focused-delegation tool surface through the head rather than through the lexical
// floor (KOP-428: looksLikeSubagentDelegationTask stays as the floor; this head only
// EXTENDS coverage to the paraphrases the floor misses).
//
// Measured 2026-11-28 by TestTurnDelegationCalibrationSoak on the bundled nomic
// sidecar. Every DELEGATE turn is a lexical-floor MISS, so the table measures only
// what the head ADDS:
//
//	DELEGATE n=10  min -0.0227  max +0.0982
//	ADJACENT n=10  min -0.0787  max +0.0406
//	WEB      n=8   min -0.1661  max -0.0679
//	SELF     n=10  min -0.1149  max -0.0358
//
// The classes DO NOT separate. ADJACENT reaches +0.0406 and overlaps the lower half of
// DELEGATE. The three highest negatives name the cause: "describe how work queues share
// load between machines" (+0.0406), "the team lead distributes the tickets each morning"
// (+0.0179) and "handle this one on your own, do not involve anyone else" (+0.0167). The
// embedding scores the TOPIC of distributing work, not the ACT of handing work to your
// own helpers. Best-F1 is -0.035 at F1 0.83, which buys recall with false positives.
//
// So the cut is set ABOVE the whole negative class, at +0.050: 0.0094 of headroom over
// the highest observed negative. At that cut the head admits 4 of the 10 held-out
// paraphrases and 0 of the 28 negatives.
//
// Losing 6 paraphrases is the correct trade here, and it is cheap for one reason: the
// lexical floor already decides the explicit class, so the head's recall is pure
// addition and a miss leaves today's behaviour. A false positive is not cheap.
// ToolProfileFocusedDelegation is EXCLUSIVE, and its branch runs ahead of the web-read
// and authoring branches, so a misrouted research turn loses web, file and authoring
// tools with nothing downstream to recover them.
//
// Re-derive on embedder change or exemplar change. Do NOT re-tune the corpora against
// the held-out set above; replace the held-out set instead.
const TurnDelegationThreshold = 0.050

// LeansDelegationTask reports whether the turn semantically reads as work to be handed
// to helper agents, without using the words the lexical floor already matches. Requires
// a real classification: an abstaining head never extends the surface.
func (tc TurnClassification) LeansDelegationTask() bool {
	return tc.Classified && tc.DelegationMargin >= TurnDelegationThreshold
}

// TurnMemoryActionThreshold is the minimum MemoryActionMargin for a turn to reach the
// focused-memory-action surface through the head rather than through the lexical floor
// (KOP-428: looksLikeMemoryBackedActionTask stays as the floor; this head only EXTENDS
// coverage to the paraphrases the floor misses).
//
// The head exists because the floor misses 12 of 15 realistic paraphrases, and 4 of
// those misses land on a HARMFUL route rather than a neutral one. Measured end to end
// on the live sidecar at sessionTurns=2, they reach focused_inspection with
// AllowRetrieval false and a six-tool filesystem surface, because the semantic
// INSPECTION head claims them (InspectionMargin +0.0040 to +0.0373) while the lexical
// inspection floor does not fire. The inspection centroid competes against connector,
// file-concept and self-contained, none of which carries personal-memory vocabulary,
// so the embedding reads "what you have saved" as a file on disk. The agent can then
// neither read memory nor retrieve.
//
// Measured 2026-11-29 by TestTurnMemoryActionCalibrationSoak on the bundled nomic
// sidecar. Every MEMORY turn is a lexical-floor MISS, so the table measures only what
// the head ADDS:
//
//	MEMORY  n=10  min +0.0110  max +0.1886
//	WRITE   n=6   min -0.1569  max -0.0477
//	SCHED   n=8   min -0.1033  max -0.0254
//	INSPECT n=10  min -0.2288  max -0.0962
//	SELF    n=10  min -0.1596  max -0.0477
//
// The classes separate cleanly: gap +0.0364, best-F1 cut -0.0250 at F1 1.0000. The
// shipped cut is +0.010, which is above best F1 and above the whole negative class,
// with 0.0354 of headroom over the highest negative. At that cut the head admits all
// 10 held-out paraphrases, all 4 of the measured misroutes, and 0 of the 34 negatives.
//
// The cut is precision-biased. A missed paraphrase leaves today's behaviour, because
// the floor is unchanged. A false positive is a new failure, and WRITE is the class
// that pays: the focused-memory-action profile admits memory-read,
// runtime-context-read, task-inspection, capability-inventory, workspace-inspect and
// inspection, and NO write tool. SCHED pays next, because the memory branch runs ahead
// of focusedExecutionTurnPolicy. A false positive on a genuine INSPECT turn is cheap,
// since inspection and workspace-inspect are both admitted.
//
// Re-derive on embedder change or exemplar change. Do NOT re-tune the corpora against
// the held-out set above; replace the held-out set instead.
const TurnMemoryActionThreshold = 0.010

// LeansMemoryBackedAction reports whether the turn semantically reads as "act on what
// you have stored about me". Requires a real classification: an abstaining head never
// extends the surface.
func (tc TurnClassification) LeansMemoryBackedAction() bool {
	return tc.Classified && tc.MemoryActionMargin >= TurnMemoryActionThreshold
}

// Classify embeds the user turn once and returns its head margins. Returns the zero
// TurnClassification (all margins 0) when the classifier or embedding client is nil,
// the text is blank, or a centroid could not be computed — callers then fall back to
// the existing deterministic heuristics rather than acting on an uncalibrated score.
func (c *TurnClassifier) Classify(ctx context.Context, userText string) TurnClassification {
	if c != nil && c.fixed != nil {
		return *c.fixed
	}
	var out TurnClassification
	if c == nil || c.ec == nil || strings.TrimSpace(userText) == "" {
		return out
	}
	cs := c.centroidSet(ctx)
	if cs.requiresTool == nil || cs.selfContained == nil {
		return out
	}
	vec, err := c.ec.EmbedSingle(ctx, userText, llm.TaskClassification)
	if err != nil {
		log.Debug().Err(err).Msg("turn classifier: embed failed; skipping margin classification")
		return out
	}
	out.Classified = true
	out.RequiresToolMargin = llm.CosineSimilarity(vec, cs.requiresTool) - llm.CosineSimilarity(vec, cs.selfContained)
	if cs.topicShift != nil && cs.topicContinuation != nil {
		out.TopicShiftMargin = llm.CosineSimilarity(vec, cs.topicShift) - llm.CosineSimilarity(vec, cs.topicContinuation)
	}
	if cs.topicContinuation != nil && cs.topicShift != nil {
		out.ContinuityMargin = llm.CosineSimilarity(vec, cs.topicContinuation) -
			max(llm.CosineSimilarity(vec, cs.topicShift), llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.intentAction != nil && cs.intentQuestion != nil && cs.intentSocial != nil {
		action := llm.CosineSimilarity(vec, cs.intentAction)
		question := llm.CosineSimilarity(vec, cs.intentQuestion)
		social := llm.CosineSimilarity(vec, cs.intentSocial)
		out.IntentActionMargin = action - max(question, social)
		out.IntentQuestionMargin = question - max(action, social)
		out.IntentSocialMargin = social - max(action, question)
	}
	if cs.schedulingTurn != nil && cs.liveWebTurn != nil {
		out.SchedulingMargin = llm.CosineSimilarity(vec, cs.schedulingTurn) -
			max(llm.CosineSimilarity(vec, cs.liveWebTurn), llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.inspectionTurn != nil && cs.connectorTurn != nil && cs.fileConceptTurn != nil {
		out.InspectionMargin = llm.CosineSimilarity(vec, cs.inspectionTurn) -
			max(llm.CosineSimilarity(vec, cs.connectorTurn), llm.CosineSimilarity(vec, cs.fileConceptTurn),
				llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.liveWebTurn != nil && cs.schedulingTurn != nil && cs.connectorTurn != nil {
		out.LiveWebMargin = llm.CosineSimilarity(vec, cs.liveWebTurn) -
			max(llm.CosineSimilarity(vec, cs.schedulingTurn), llm.CosineSimilarity(vec, cs.connectorTurn),
				llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.communicationCommand != nil && cs.communicationQuestion != nil && cs.connectorTurn != nil {
		out.CommunicationMargin = llm.CosineSimilarity(vec, cs.communicationCommand) -
			max(llm.CosineSimilarity(vec, cs.communicationQuestion), llm.CosineSimilarity(vec, cs.connectorTurn),
				llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.delegationTask != nil && cs.delegationAdjacent != nil && cs.liveWebTurn != nil {
		out.DelegationMargin = llm.CosineSimilarity(vec, cs.delegationTask) -
			max(llm.CosineSimilarity(vec, cs.delegationAdjacent), llm.CosineSimilarity(vec, cs.liveWebTurn),
				llm.CosineSimilarity(vec, cs.selfContained))
	}
	if cs.memoryActionTurn != nil && cs.inspectionTurn != nil && cs.fileConceptTurn != nil {
		out.MemoryActionMargin = llm.CosineSimilarity(vec, cs.memoryActionTurn) -
			max(llm.CosineSimilarity(vec, cs.inspectionTurn), llm.CosineSimilarity(vec, cs.fileConceptTurn),
				llm.CosineSimilarity(vec, cs.selfContained))
	}
	return out
}
