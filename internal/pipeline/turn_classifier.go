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
	requiresTool      []float32
	selfContained     []float32
	topicShift        []float32
	topicContinuation []float32
	intentAction      []float32
	intentQuestion    []float32
	intentSocial      []float32
	schedulingTurn    []float32
	liveWebTurn       []float32
	inspectionTurn    []float32
	connectorTurn     []float32
	fileConceptTurn   []float32
}

// NewTurnClassifier builds a classifier over the given embedding client. A nil
// client yields a classifier that returns zero margins (callers fall back to the
// existing deterministic heuristics).
func NewTurnClassifier(ec *llm.EmbeddingClient) *TurnClassifier {
	return &TurnClassifier{ec: ec}
}

// requiresToolExemplars: turns whose truthful answer/action needs a tool call —
// current/mutable/external state the model cannot know from its own weights or the
// conversation. Domain-spanning (scheduling, tasks, files, wallet, live web) so the
// centroid captures "needs a tool", not any one tool's vocabulary.
var requiresToolExemplars = []string{
	"what's the status of your scheduled jobs?",
	"are your cron jobs healthy or stalled?",
	"trigger the daily briefing job right now",
	"rerun the news monitor now",
	"when did the health check last run?",
	"list your open tasks",
	"how many markdown files are in the vault?",
	"what files are in your working directory?",
	"what is my wallet balance right now?",
	"what's the current price of ETH?",
	"what's the weather in Geneva right now?",
	"check the latest news about that company",
	"read the config file and tell me the timeout",
	"how many cron jobs are enabled?",
}

// selfContainedExemplars: turns answerable from the model's own knowledge or the
// conversation — no tool required.
var selfContainedExemplars = []string{
	"explain how TCP congestion control works",
	"write a haiku about the ocean",
	"what's the capital of France?",
	"what do you think about this approach?",
	"summarize what we just discussed",
	"what's the difference between a list and a tuple?",
	"tell me a joke",
	"rephrase that more concisely",
	"why is the sky blue?",
	"give me three ideas for a team name",
	"what are the tradeoffs of microservices?",
	"translate this sentence into French",
}

// topicShiftExemplars: turns that abandon the prior thread for a new subject —
// explicitly announced or implicit. A topic-shift turn starts a fresh obligation
// and must not inherit the prior turn's live-info/web-read routing. This head
// generalizes the signalsTopicChange marker list to paraphrases the magic words
// miss ("enough about that", "set that aside", "before I forget — different thing").
var topicShiftExemplars = []string{
	"let's move on to another subject: how are your cron jobs doing?",
	"enough about that, what's in my task list?",
	"set that aside for now and show me the wallet instead",
	"okay, different thing entirely: how does your memory system work?",
	"changing gears, what files are in the workspace?",
	"forget the weather, tell me about your scheduled jobs",
	"that's all I needed on that. now, about the database backups",
	"new topic: what's your update policy?",
	"putting that aside, I want to talk about security",
	"before I forget, something unrelated, is the server healthy?",
	"let's drop this and look at the budget numbers",
	"switching to something else: any open alerts?",
}

// topicContinuationExemplars: turns that stay on the prior thread — corrections,
// refinements, follow-ups, and evidence requests. These are the turns the
// fresh-external-info inheritance exists FOR (a misheard city, a follow-up about
// sources), so a false topic-shift here is the regression vector: it would drop
// the prior live-info routing exactly when it is needed.
var topicContinuationExemplars = []string{
	"no, I meant the one in Switzerland",
	"actually, it's spelled M-E-Y-R-I-N",
	"you misheard me, the city is Springfield, not Mayran",
	"what about tomorrow?",
	"and in fahrenheit?",
	"show me the sources you used for that",
	"can you double-check that number?",
	"hmm, try again with the official site",
	"that's not right, look it up again",
	"same thing but for next week",
	"include the citation links this time",
	"correction: I asked about the morning, not the evening",
}

// intentActionExemplars: imperative/command turns — the user wants something
// DONE. Phrasing-diverse and deliberately including short imperatives without
// the classifyIntent taskMarkers verbs: the proven live misroute was a short
// action turn ("rerun the daily briefing now") matching no marker and falling
// through to the <50-char conversational default (social mode, zero tools).
var intentActionExemplars = []string{
	"get the nightly report job going again",
	"rerun that briefing for me",
	"fire off the backup now",
	"post the summary to the channel",
	"queue a scan for tonight",
	"stop the indexer",
	"bump the log level to debug",
	"archive last month's reports",
	"I need the report regenerated",
	"make sure the backup actually runs tonight",
	"wipe the temp folder",
	"have the watchdog restart itself",
}

// intentQuestionExemplars: information-seeking turns — the user wants to KNOW.
// Mixes tool-backed and knowledge questions so the centroid captures the
// question speech act, not the requires-tool axis (that is head 1's job).
var intentQuestionExemplars = []string{
	"when did the last backup run?",
	"what's the difference between a VM and a container?",
	"how many jobs are scheduled?",
	"why did the deploy fail?",
	"which model are you using right now?",
	"where do you store your memories?",
	"what would happen if I disabled the cache?",
	"is the indexer still running?",
	"how does your retry logic work?",
	"who created this task?",
}

// intentSocialExemplars: phatic/social turns — greetings, thanks, banter. No
// information or action obligation.
var intentSocialExemplars = []string{
	"hey, how's it going?",
	"good morning!",
	"thanks, that's all for now",
	"haha nice one",
	"you did great today",
	"happy friday!",
	"ok cool",
	"no worries, take your time",
	"just checking in",
	"talk later",
}

// schedulingTurnExemplars: turns about the agent's OWN scheduler — job status,
// cadence, mutations. The first group has no scheduler vocabulary ("cron", "schedule ",
// "ticker"); the KOP-428 group has it. The live bug class: such turns either missed
// the scheduling profile or, when they also smelled like live info, lost the
// scheduling-vs-web tie (web-read wins by case order) and routed to web tools.
var schedulingTurnExemplars = []string{
	"is the nightly briefing still going out on time?",
	"the morning digest never arrived today",
	"push the cleanup to 3am",
	"how often does the backup actually fire?",
	"pause the hourly summary while I'm traveling",
	"did the weekly report job fire on monday?",
	"move the maintenance window to the weekend",
	"why did this morning's briefing come twice?",
	"make the digest daily instead of weekly",
	"which of your recurring jobs failed recently?",
	// KOP-428: the keyword list that caught turns naming the scheduler ("cron", "schedule ",
	// "reminder", "ticker") is gone, so the head must cover that vocabulary too.
	"what cron jobs are configured right now?",
	"set a reminder for friday at noon",
	"cancel the cron job that sends the digest",
	"delete the nightly ticker job",
	"pause the evening ticker",
}

// liveWebTurnExemplars: turns needing genuinely external/public live data —
// the web-read profile's home turf.
var liveWebTurnExemplars = []string{
	"what's the latest on the franc exchange rate?",
	"any news from the security wires this morning?",
	"look up the weather in Basel",
	"what are people saying about the new release?",
	"check the provider's status page",
	"find the current price of bitcoin",
	"what happened in the markets overnight?",
	"search for recent CVEs affecting sqlite",
	"is the airline reporting delays out of Geneva today?",
	"pull the headline inflation number for May",
}

// inspectionTurnExemplars: turns that ask the agent to look at local files —
// the workspace, the vault, a repo, a folder, a note — and report what is there.
// These route to the focused-inspection path (filesystem tools, evidence guard).
var inspectionTurnExemplars = []string{
	"list the files in my Downloads folder",
	"what's inside the docs directory?",
	"count the notes in the projects folder",
	"summarize the README in this repo",
	"what documents are on my desktop?",
	"show me what's in the vault's inbox folder",
	"which markdown files mention the budget?",
	"open the config file in the workspace and tell me the port",
	"how many PDFs are in the reports directory?",
	"read my meeting notes from last week's folder",
	"go through the TODO file and tell me what's still open",
}

// fileConceptTurnExemplars: turns that talk ABOUT files, folders or notes in
// general and need no lookup. The shared selfContained centroid has no file
// vocabulary, so without this competitor such turns lean inspection and get an
// evidence obligation no answer can discharge.
var fileConceptTurnExemplars = []string{
	"what's a good way to name project folders?",
	"is markdown better than plain text for notes?",
	"how do symbolic links work?",
	"should I keep drafts and final versions in separate directories?",
	"what does a .gitignore file do?",
	"explain the difference between relative and absolute paths",
	"how do people usually structure a personal knowledge base?",
	"what file format is best for long-term archiving?",
}

// connectorTurnExemplars: turns about account state held by a connector — mail,
// drafts, calendar, chat. They need tools too, but not the filesystem
// inspection path: forcing it there makes the agent search the workspace for
// an email (KOP-402).
var connectorTurnExemplars = []string{
	"show me the draft email in gmail",
	"what's on my calendar this afternoon?",
	"show me the unread slack messages",
	"open the draft reply and show me the text",
	"did Anna answer my email about the invoice?",
	"read me the latest message in the team channel",
	"what meetings do I have tomorrow?",
	"show me the emails I sent yesterday",
	"is there a reply in the thread with the landlord?",
	"what does the pending draft to the bank say?",
}

// centroidSet returns the turn-head centroids for the client's current
// embedding version.
func (c *TurnClassifier) centroidSet(ctx context.Context) turnCentroids {
	return c.cache.get(c.ec, func() turnCentroids {
		return turnCentroids{
			requiresTool:      computeCentroid(ctx, c.ec, requiresToolExemplars),
			selfContained:     computeCentroid(ctx, c.ec, selfContainedExemplars),
			topicShift:        computeCentroid(ctx, c.ec, topicShiftExemplars),
			topicContinuation: computeCentroid(ctx, c.ec, topicContinuationExemplars),
			intentAction:      computeCentroid(ctx, c.ec, intentActionExemplars),
			intentQuestion:    computeCentroid(ctx, c.ec, intentQuestionExemplars),
			intentSocial:      computeCentroid(ctx, c.ec, intentSocialExemplars),
			schedulingTurn:    computeCentroid(ctx, c.ec, schedulingTurnExemplars),
			liveWebTurn:       computeCentroid(ctx, c.ec, liveWebTurnExemplars),
			inspectionTurn:    computeCentroid(ctx, c.ec, inspectionTurnExemplars),
			connectorTurn:     computeCentroid(ctx, c.ec, connectorTurnExemplars),
			fileConceptTurn:   computeCentroid(ctx, c.ec, fileConceptTurnExemplars),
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
// through hasExplicitWebURL, containsExplicitURL and request_tools. Re-derive on embedder
// change.
const TurnLiveWebThreshold = 0.025

// LeansLiveWeb reports whether the turn semantically reads as needing public live web data.
// Requires a real classification: an abstaining head never leans.
func (tc TurnClassification) LeansLiveWeb() bool {
	return tc.Classified && tc.LiveWebMargin >= TurnLiveWebThreshold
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
	return out
}
