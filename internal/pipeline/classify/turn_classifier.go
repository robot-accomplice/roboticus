package classify

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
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
	artifactWriteTurn        []float32
	forbidWriteTurn          []float32
	inlineCodeTurn           []float32
	generalKnowledgeQuestion []float32
	personalRecallQuestion   []float32
}

// NewTurnClassifier builds a classifier over the given embedding client. A nil
// client yields a classifier that returns zero margins (callers fall back to the
// existing deterministic heuristics).
func NewTurnClassifier(ec *llm.EmbeddingClient) *TurnClassifier {
	return &TurnClassifier{ec: ec}
}

// NewFixedTurnClassifier returns a classifier whose Classify always returns tc. It is the
// test seam for pipeline-level tests that need a head to decide without a live embedder.
func NewFixedTurnClassifier(tc TurnClassification) *TurnClassifier {
	return &TurnClassifier{fixed: &tc}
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
			artifactWriteTurn:        computeCentroid(ctx, c.ec, artifactWriteTurnExemplars),
			forbidWriteTurn:          computeCentroid(ctx, c.ec, forbidWriteTurnExemplars),
			inlineCodeTurn:           computeCentroid(ctx, c.ec, inlineCodeTurnExemplars),
			generalKnowledgeQuestion: computeCentroid(ctx, c.ec, generalKnowledgeQuestionExemplars),
			personalRecallQuestion:   computeCentroid(ctx, c.ec, personalRecallQuestionExemplars),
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
	// ArtifactWriteMargin is cos(turn, artifactWriteTurn) minus the best of
	// cos(turn, inspectionTurn), cos(turn, fileConceptTurn), cos(turn, inlineCodeTurn),
	// cos(turn, forbidWriteTurn) and cos(turn, selfContained). Positive leans
	// "the user wants a persistent file/note written on disk" (#356).
	ArtifactWriteMargin float64
	// ForbidWriteMargin is cos(turn, forbidWriteTurn) minus the best of
	// cos(turn, artifactWriteTurn), cos(turn, inspectionTurn),
	// cos(turn, fileConceptTurn) and cos(turn, selfContained) (#356).
	ForbidWriteMargin float64
	// GeneralKnowledgeMargin is cos(turn, generalKnowledgeQuestion) minus the best of
	// cos(turn, personalRecallQuestion), cos(turn, requiresTool) and
	// cos(turn, topicContinuation) (KOP-24). Positive leans "answerable from world
	// knowledge; skip personal memory recall".
	GeneralKnowledgeMargin float64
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
	if cs.artifactWriteTurn != nil && cs.forbidWriteTurn != nil && cs.inlineCodeTurn != nil &&
		cs.inspectionTurn != nil && cs.fileConceptTurn != nil {
		writeSim := llm.CosineSimilarity(vec, cs.artifactWriteTurn)
		forbidSim := llm.CosineSimilarity(vec, cs.forbidWriteTurn)
		inspectSim := llm.CosineSimilarity(vec, cs.inspectionTurn)
		conceptSim := llm.CosineSimilarity(vec, cs.fileConceptTurn)
		inlineSim := llm.CosineSimilarity(vec, cs.inlineCodeTurn)
		selfSim := llm.CosineSimilarity(vec, cs.selfContained)
		out.ArtifactWriteMargin = writeSim - max(inspectSim, conceptSim, inlineSim, forbidSim, selfSim)
		out.ForbidWriteMargin = forbidSim - max(writeSim, inspectSim, conceptSim, selfSim)
	}
	if cs.generalKnowledgeQuestion != nil && cs.personalRecallQuestion != nil && cs.topicContinuation != nil {
		gkSim := llm.CosineSimilarity(vec, cs.generalKnowledgeQuestion)
		recallSim := llm.CosineSimilarity(vec, cs.personalRecallQuestion)
		toolSim := llm.CosineSimilarity(vec, cs.requiresTool)
		contSim := llm.CosineSimilarity(vec, cs.topicContinuation)
		out.GeneralKnowledgeMargin = gkSim - max(recallSim, toolSim, contSim)
	}
	return out
}
