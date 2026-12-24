package classify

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

// TurnArtifactWriteThreshold is the high-confidence ArtifactWriteMargin required
// to set RequireArtifactWrite and take ToolProfileFocusedAuthoring (#356, #363).
//
// Measured 2026-12-24 by TestTurnWriteIntentCalibrationSoak on the bundled
// nomic-embed-text-v1.5 sidecar across 72 prompts (including the #363 live
// false alarms "Give me a Python function that writes a CSV file" at +0.0073
// and "What would you change in ./server.py?" at +0.0060):
//
//	POSITIVE_WRITES      n=18  min -0.0209  med +0.0175  max +0.0754
//	NON_WRITE_Q_AND_CODE n=22  min -0.1153  med -0.0228  max +0.0073
//	PURE_REFUSALS        n=22  min -0.1372  med -0.1023  max -0.0344
//	MIXED_REFUSAL_WRITE  n=10  min -0.1133  med -0.0679  max -0.0331
//
// High-confidence cut at +0.025 (+0.0177 clearance above the highest false alarm
// +0.0073): weak or ambiguous margins never force a write obligation, preventing
// unrequested file writes on code-in-chat or advice questions. Registered write
// tools (write_file, edit_file) are pinned by operation class on
// focused_inspection in the pruner (internal/daemon/daemon_adapters_toolpruning.go),
// so write requests that fall below this cut still receive read_file, write_file,
// and edit_file on the final surface and let the model decide.
// Re-derive on embedder or exemplar change.
const TurnArtifactWriteThreshold = 0.025

// LeansArtifactWrite reports whether the turn semantically reads as a request
// to create, write, save, or update a persistent file/note on disk (#356).
// Requires a real classification: an abstaining head never forces a write.
func (tc TurnClassification) LeansArtifactWrite() bool {
	return tc.Classified && tc.ArtifactWriteMargin >= TurnArtifactWriteThreshold
}

// TurnGeneralKnowledgeThreshold is the minimum GeneralKnowledgeMargin for a
// question turn to skip personal memory recall and answer from world knowledge
// (KOP-24).
//
// Measured 2026-12-24 by TestTurnGeneralKnowledgeCalibrationSoak on the bundled
// nomic-embed-text-v1.5 sidecar across 31 held-out prompts:
//
//	GENERAL_KNOWLEDGE n=12  min -0.0164  med +0.0475  max +0.1098 (11/12 > 0.000)
//	PERSONAL_RECALL   n=10  min -0.1292  med -0.0801  max -0.0233
//	TOOL_GROUNDED     n=5   min -0.1378  med -0.0710  max -0.0450
//	CONTINUATION      n=4   min -0.1161  med -0.0755  max -0.0311
//
// Precision-biased strict cut at > 0.000 (+0.0233 clearance above the highest
// negative -0.0233): 0 of 19 personal-recall, tool-grounded, or continuation
// questions skip retrieval; 11 of 12 general-knowledge questions (including
// phrasings with no "explain"/"why"/"how" keywords) skip memory recall cleanly.
// Re-derive on embedder or exemplar change.
const TurnGeneralKnowledgeThreshold = 0.0

// LeansGeneralKnowledge reports whether the turn semantically reads as a
// self-contained world-knowledge or technical question rather than a personal
// memory-recall, tool-grounded, or thread-continuation question (KOP-24).
// Strict > comparison ensures an unset zero margin never skips retrieval.
func (tc TurnClassification) LeansGeneralKnowledge() bool {
	return tc.Classified && tc.GeneralKnowledgeMargin > TurnGeneralKnowledgeThreshold
}
