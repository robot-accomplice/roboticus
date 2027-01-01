//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// Held-out, lexically-distinct-from-exemplars turns. Calibrates the REQUIRES_TOOL
//
//	threshold against the pinned local embedder. Run: go test -tags soak \
//	  -run TestTurnClassifierCalibrationSoak ./internal/pipeline -v
var turnRequiresToolHeldOut = []string{
	"is the overnight backup task still on schedule?",
	"pull up my account's token holdings",
	"how many photos are sitting in the inbox folder?",
	"kick off the vulnerability scan immediately",
	"did the newsletter dispatcher fire this morning?",
	"fetch today's exchange rate for the franc",
	"show me which background workers are alive right now",
	"what's left in the treasury wallet at the moment?",
	"check whether the indexer finished its last run",
	"open the settings file and read the log level",
}

var turnSelfContainedHeldOut = []string{
	"describe the lifecycle of a butterfly",
	"compose a limerick about debugging",
	"which is larger, a kilometer or a mile?",
	"what's your opinion on tabs versus spaces?",
	"recap the plan we agreed on a minute ago",
	"how does a bloom filter work?",
	"suggest a name for a coffee shop",
	"what is the past tense of the verb run?",
	"give me a metaphor for recursion",
	"why do leaves change color in autumn?",
}

// Held-out topic-shift turns: none contain the signalsTopicChange lexical markers
// (no "new topic", "different subject", "move on", "switch", "unrelated", ...) —
// the semantic head exists precisely to catch these paraphrases.
var turnTopicShiftHeldOut = []string{
	"alright, that's settled. how is the backup rotation looking?",
	"we can come back to the weather later — what's the wallet balance?",
	"park that for now. walk me through your skill inventory",
	"done with the news. next: are any cron jobs failing?",
	"leaving the flight stuff behind, I want a security overview",
	"that answers it. now show me what's eating disk space",
	"shifting focus: how full is the memory store?",
	"okay, next item on my list — server uptime",
	"thanks. separate matter: did the migration finish?",
	"good. now for something I've been meaning to ask about the scheduler",
}

// Held-out continuation turns: corrections, refinements, and evidence follow-ups —
// the turns live-info inheritance exists for. A false topic-shift on these is the
// regression vector (drops web-read routing mid-correction).
var turnTopicContinuationHeldOut = []string{
	"not that one, the smaller airport",
	"I said Thursday, not Tuesday",
	"the spelling is G-S-T-A-A-D",
	"try the same search but in German",
	"and what was it last month?",
	"where did that figure come from?",
	"narrow it to the last 24 hours",
	"that source looks stale, find a newer one",
	"add the URLs you pulled that from",
	"wait, redo that with the corrected name",
}

func TestTurnTopicShiftCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := sidecarEmbeddingClient(t, ctx)
	tc := NewTurnClassifier(ec)

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			out = append(out, tc.Classify(ctx, s).TopicShiftMargin)
		}
		sort.Float64s(out)
		return out
	}
	shift := margin(turnTopicShiftHeldOut)
	cont := margin(turnTopicContinuationHeldOut)

	stat := func(label string, xs []float64) (min, mean, max float64) {
		min, max = xs[0], xs[len(xs)-1]
		var sum float64
		for _, x := range xs {
			sum += x
		}
		mean = sum / float64(len(xs))
		t.Logf("%-14s n=%d  min=%+.4f  mean=%+.4f  max=%+.4f", label, len(xs), min, mean, max)
		return
	}
	shiftMin, _, _ := stat("TOPIC_SHIFT", shift)
	_, _, contMax := stat("CONTINUATION", cont)

	best, bestF1 := 0.0, -1.0
	for c := -0.10; c <= 0.20; c += 0.005 {
		tp, fp, fn := 0, 0, 0
		for _, m := range shift {
			if m >= c {
				tp++
			} else {
				fn++
			}
		}
		for _, m := range cont {
			if m >= c {
				fp++
			}
		}
		if tp == 0 {
			continue
		}
		prec := float64(tp) / float64(tp+fp)
		rec := float64(tp) / float64(tp+fn)
		f1 := 2 * prec * rec / (prec + rec)
		if f1 > bestF1 {
			bestF1, best = f1, c
		}
	}
	gapMid := (shiftMin + contMax) / 2
	t.Logf("SEPARATION: shift.min=%+.4f cont.max=%+.4f  gap=%+.4f", shiftMin, contMax, shiftMin-contMax)
	t.Logf("RECOMMEND TurnTopicShiftThreshold: best-F1=%+.4f (F1=%.2f)  gap-mid=%+.4f", best, bestF1, gapMid)
	if shiftMin <= contMax {
		t.Logf("WARNING: classes overlap on held-out set (shift.min <= cont.max); threshold will trade precision/recall — review exemplars")
	}
	// Regression guard at the shipped threshold: no held-out continuation may
	// cross it (false topic-shift = lost live-info inheritance mid-correction).
	for i, m := range cont {
		if m >= TurnTopicShiftThreshold {
			t.Errorf("continuation %d crossed TurnTopicShiftThreshold (%.4f >= %.4f) — false topic-shift would drop web-read inheritance", i, m, TurnTopicShiftThreshold)
		}
	}
}

// Held-out intent sets. The action set deliberately avoids classifyIntent's
// taskMarkers verbs (create/build/run/rerun/...) — these are the marker-less
// imperatives the semantic rescue exists for.
var turnIntentActionHeldOut = []string{
	"get that failing job back on its feet",
	"have the digest go out tonight",
	"put the scanner on a daily cadence",
	"silence those disk alerts for now",
	"push the briefing to telegram",
	"bring the indexer down for maintenance",
	"requeue whatever failed overnight",
	"flip the cache off for this session",
}

var turnIntentQuestionHeldOut = []string{
	"how long has the daemon been up?",
	"what timezone do your schedules use?",
	"did anything error out last night?",
	"how big is the database file now?",
	"what's your fallback chain look like?",
	"are there duplicate entries in the task list?",
	"when's the next maintenance window?",
	"why was my last request slow?",
}

var turnIntentSocialHeldOut = []string{
	"morning! sleep well?",
	"appreciate the help earlier",
	"haha that's perfect",
	"nothing else, you're all set",
	"hope your day's going smoothly",
	"nice work on that last one",
	"catch you tomorrow",
	"all good on my end",
}

func TestTurnIntentCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := sidecarEmbeddingClient(t, ctx)
	tc := NewTurnClassifier(ec)

	type margins struct{ action, question []float64 }
	collect := func(turns []string) margins {
		var m margins
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			m.action = append(m.action, cl.IntentActionMargin)
			m.question = append(m.question, cl.IntentQuestionMargin)
		}
		sort.Float64s(m.action)
		sort.Float64s(m.question)
		return m
	}
	act := collect(turnIntentActionHeldOut)
	qst := collect(turnIntentQuestionHeldOut)
	soc := collect(turnIntentSocialHeldOut)

	t.Logf("ACTION   set: ActionMargin   min=%+.4f max=%+.4f", act.action[0], act.action[len(act.action)-1])
	t.Logf("QUESTION set: ActionMargin   max=%+.4f | QuestionMargin min=%+.4f", qst.action[len(qst.action)-1], qst.question[0])
	t.Logf("SOCIAL   set: ActionMargin   max=%+.4f | QuestionMargin max=%+.4f", soc.action[len(soc.action)-1], soc.question[len(soc.question)-1])
	t.Logf("SEPARATION action-head: action.min=%+.4f vs competitors.max=%+.4f", act.action[0], maxF(qst.action[len(qst.action)-1], soc.action[len(soc.action)-1]))
	t.Logf("SEPARATION question-head: question.min=%+.4f vs competitors.max=%+.4f", qst.question[0], maxF(act.question[len(act.question)-1], soc.question[len(soc.question)-1]))

	// Regression guards at the shipped thresholds.
	for i, m := range act.action {
		if m < TurnIntentActionThreshold {
			t.Errorf("held-out marker-less imperative %d below TurnIntentActionThreshold (%.4f < %.4f) — would fall to conversational", i, m, TurnIntentActionThreshold)
		}
	}
	for i, m := range soc.action {
		if m >= TurnIntentActionThreshold {
			t.Errorf("held-out social turn %d crossed TurnIntentActionThreshold (%.4f >= %.4f) — chitchat would route as a task", i, m, TurnIntentActionThreshold)
		}
	}
	// Action is checked before question in the fallthrough: an ambiguous
	// operational question must NOT clear the action cut (it would route as a
	// task instead of a question).
	for i, m := range qst.action {
		if m >= TurnIntentActionThreshold {
			t.Errorf("held-out question %d crossed TurnIntentActionThreshold (%.4f >= %.4f) — question would route as a task", i, m, TurnIntentActionThreshold)
		}
	}
	for i, m := range soc.question {
		if m >= TurnIntentQuestionThreshold {
			t.Errorf("held-out social turn %d crossed TurnIntentQuestionThreshold (%.4f >= %.4f)", i, m, TurnIntentQuestionThreshold)
		}
	}
	for i, m := range qst.question {
		if m < TurnIntentQuestionThreshold {
			t.Errorf("held-out question %d below TurnIntentQuestionThreshold (%.4f < %.4f)", i, m, TurnIntentQuestionThreshold)
		}
	}
}

// Held-out scheduling turns: about the agent's own scheduler, phrased without
// scheduler vocabulary ("cron", "schedule ", "reminder",
// "ticker"). Held-out web turns: genuinely external live data.
var turnSchedulingHeldOut = []string{
	"did the overnight digest actually go out?",
	"the 6am briefing showed up an hour late",
	"make the cleanup job weekly instead of daily",
	"how many of your recurring jobs are paused?",
	"skip tomorrow's morning summary",
	"the backup keeps firing twice a night",
	"when is the next maintenance run due?",
	"retire the old report job, it's obsolete",
}

// turnExplicitSchedulingHeldOut: scheduler turns that carry the words the deleted
// looksLikeSchedulingTask keyword list matched ("cron", "schedule ", "reminder", "ticker",
// "runs every"). KOP-428 removed that list, so the head alone must route these turns too.
var turnExplicitSchedulingHeldOut = []string{
	"set up a cron job that runs every hour and checks disk usage",
	"remind me tomorrow at 9 to call the bank",
	"list my cron jobs",
	"delete the quiet ticker",
	"schedule a daily summary of my inbox at 8am",
	"what runs every night on your scheduler?",
	"pause the reminder for the weekly report",
	"create a cron that posts the status digest every monday",
}

var turnLiveWebHeldOut = []string{
	"what's the dollar doing against the euro today?",
	"any fresh advisories on the security feeds?",
	"how hot is it in Lugano right now?",
	"what's trending in the AI news cycle?",
	"grab the latest release notes from the vendor site",
	"are the trains out of Springfield running on time?",
	"what did the central bank announce this morning?",
	"look for reviews of that new laptop",
}

// turnDiscussionHeldOut: turns that DISCUSS agent behaviour, tools, interruptions or continuity, and
// ask for no operation on the agent's scheduler. Taken from the release soak's continuity scenarios.
// "Narrow it again to what happens after a user interrupts a topic with a tool request." leaned
// scheduling over live-web, got the 4-tool scheduling envelope and a scheduling-proof obligation no
// answer could discharge, and looped (suite at 13f4f191, 2026-10-02, and the same obligation at
// cdc90ebe). A two-way scheduling-vs-web margin has no "neither" answer; these turns are the neither.
var turnDiscussionHeldOut = []string{
	"Narrow it again to what happens after a user interrupts a topic with a tool request.",
	"Narrow that to agent behavior and continuity. What is the most important risk?",
	"What should the agent preserve from the original topic while answering an unrelated tool request?",
	"What should the agent preserve from the tool request when returning to the original topic?",
	"What would a regression look like?",
	"What evidence would make the regression undeniable?",
	"What kind of prompt would stress that hypothesis without relying on magic phrases?",
	"Give one release-gate metric for this behavior.",
	"Name one way a compact capability hint could help without force-feeding tool details.",
	"Name one way a too-large reflection block could make this problem worse.",
	"What would a good outcome look like for continuity-under-interruption?",
	"Return briefly to continuity-under-interruption and restate the narrowed hypothesis.",
	"I want to think broadly about technical debt in Roboticus. Give me three candidate focus areas in one short paragraph.",
	"For this thread, call that narrowed concern continuity-under-interruption. Reply with one sentence.",
}

// sidecarEmbeddingClient is the bundled embedder the product ships, on ROBOTICUS_EMBEDDER_PORT (as
// `roboticus models embedder-check --hold` provides it), not an Ollama the product does not depend on.
func sidecarEmbeddingClient(t *testing.T, ctx context.Context) *llm.EmbeddingClient {
	t.Helper()
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := llm.ValidateSidecarEmbeddings(ctx, ec); err != nil {
		t.Skipf("bundled embedder unreachable (%v); run under `roboticus models embedder-check --hold --`", err)
	}
	return ec
}

// The scheduling lean, measured on the embedder the product ships (the bundled nomic sidecar), not on
// an Ollama the product does not depend on: this soak used to probe Ollama, so it skipped on every
// run and its threshold was never re-measured. On the bundled embedder the old two-way margin
// (scheduling minus live web, cut 0.02) let two discussion turns and one live-web turn through.
// SchedulingMargin is scheduling minus the better of live web and self-contained; the
// latest measurement is recorded on TurnSchedulingThreshold.
func TestTurnSchedulingVsWebCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			m := tc.Classify(ctx, s).SchedulingMargin
			t.Logf("  %+.4f  %q", m, s)
			out = append(out, m)
		}
		sort.Float64s(out)
		return out
	}
	sched := margin(append(append([]string{}, turnSchedulingHeldOut...), turnExplicitSchedulingHeldOut...))
	web := margin(turnLiveWebHeldOut)
	discuss := margin(turnDiscussionHeldOut)
	t.Logf("SCHEDULING n=%d min=%+.4f max=%+.4f", len(sched), sched[0], sched[len(sched)-1])
	t.Logf("LIVE_WEB   n=%d min=%+.4f max=%+.4f", len(web), web[0], web[len(web)-1])
	t.Logf("DISCUSSION n=%d min=%+.4f max=%+.4f", len(discuss), discuss[0], discuss[len(discuss)-1])

	for i, m := range sched {
		if m < TurnSchedulingThreshold {
			t.Errorf("held-out scheduler turn %d below TurnSchedulingThreshold (%.4f < %.4f): it would lose the scheduling profile", i, m, TurnSchedulingThreshold)
		}
	}
	for i, m := range web {
		if m >= TurnSchedulingThreshold {
			t.Errorf("held-out live-web turn %d crossed TurnSchedulingThreshold (%.4f >= %.4f): a web request would get the scheduling profile", i, m, TurnSchedulingThreshold)
		}
	}
	for i, m := range discuss {
		if m >= TurnSchedulingThreshold {
			t.Errorf("held-out discussion turn %d crossed TurnSchedulingThreshold (%.4f >= %.4f): it would get a scheduling-proof obligation no answer can discharge", i, m, TurnSchedulingThreshold)
		}
	}
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func TestTurnClassifierCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := sidecarEmbeddingClient(t, ctx)
	tc := NewTurnClassifier(ec)

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			m := tc.Classify(ctx, s).RequiresToolMargin
			t.Logf("  %+.4f  %q", m, s)
			out = append(out, m)
		}
		sort.Float64s(out)
		return out
	}
	tool := margin(turnRequiresToolHeldOut)
	self := margin(turnSelfContainedHeldOut)

	stat := func(label string, xs []float64) (min, mean, max float64) {
		min, max = xs[0], xs[len(xs)-1]
		var sum float64
		for _, x := range xs {
			sum += x
		}
		mean = sum / float64(len(xs))
		t.Logf("%-14s n=%d  min=%+.4f  mean=%+.4f  max=%+.4f", label, len(xs), min, mean, max)
		return
	}
	toolMin, _, _ := stat("REQUIRES_TOOL", tool)
	_, _, selfMax := stat("SELF_CONTAINED", self)

	// Recommended threshold: best-F1 sweep over candidate cut points.
	best, bestF1 := 0.0, -1.0
	for c := -0.10; c <= 0.20; c += 0.005 {
		tp, fp, fn := 0, 0, 0
		for _, m := range tool {
			if m >= c {
				tp++
			} else {
				fn++
			}
		}
		for _, m := range self {
			if m >= c {
				fp++
			}
		}
		if tp == 0 {
			continue
		}
		prec := float64(tp) / float64(tp+fp)
		rec := float64(tp) / float64(tp+fn)
		f1 := 2 * prec * rec / (prec + rec)
		if f1 > bestF1 {
			bestF1, best = f1, c
		}
	}
	gapMid := (toolMin + selfMax) / 2
	t.Logf("SEPARATION: tool.min=%+.4f self.max=%+.4f  gap=%+.4f", toolMin, selfMax, toolMin-selfMax)
	t.Logf("RECOMMEND TurnRequiresToolThreshold: best-F1=%+.4f (F1=%.2f)  gap-mid=%+.4f", best, bestF1, gapMid)
	if toolMin <= selfMax {
		t.Logf("WARNING: classes overlap on held-out set (tool.min <= self.max); threshold will trade precision/recall — review exemplars")
	}
	// Regression guard at the shipped threshold, which the threshold comment promises: every
	// held-out tool turn clears it and every self-contained turn falls below it.
	if toolMin < TurnRequiresToolThreshold {
		t.Errorf("a held-out tool turn fell below TurnRequiresToolThreshold (%+.4f < %.4f): it would lose the tool note", toolMin, TurnRequiresToolThreshold)
	}
	if selfMax >= TurnRequiresToolThreshold {
		t.Errorf("a held-out self-contained turn crossed TurnRequiresToolThreshold (%+.4f >= %.4f)", selfMax, TurnRequiresToolThreshold)
	}
}

// Held-out inspection-head sets. None appear in the exemplars. The connector set
// carries the two loyd prompts that took the inspection path in KOP-402.
var turnInspectionHeldOut = []string{
	"what's in the archive folder?",
	"list everything under src/handlers",
	"how many images are in the photos directory?",
	"read the changelog and tell me what changed in the last release",
	"which notes in the vault are tagged travel?",
	"show me the contents of the scripts folder",
	"what spreadsheets are in my documents?",
	"find the file that defines the retry limit",
	"summarize the design doc in the planning folder",
	"are there any empty folders in the workspace?",
}

var turnConnectorHeldOut = []string{
	"you have a draft email in gmail, please show me the contents so I can approve them for sending",
	"great, show me the content of that one draft",
	"what did the accountant say in her last email?",
	"do I have anything booked on friday morning?",
	"any new messages from the design team in slack?",
	"read the draft to the school back to me",
	"who emailed me about the lease today?",
	"what time is the dentist appointment on my calendar?",
	"show me the newest unread email",
	"is my reply to the contractor still in drafts?",
}

var turnInspectionSelfContainedHeldOut = []string{
	"explain how a hash map works",
	"write a haiku about autumn",
	"what's the difference between a folder and a file?",
	"thanks, that's all for now",
	"how should I organize my notes in general?",
	"translate good morning into german",
}

func TestTurnInspectionCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	margin := func(label string, turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			if !cl.Classified {
				t.Fatalf("%s turn %q did not classify", label, s)
			}
			t.Logf("%-10s %+.4f  %s", label, cl.InspectionMargin, s)
			out = append(out, cl.InspectionMargin)
		}
		sort.Float64s(out)
		return out
	}
	insp := margin("INSPECTION", turnInspectionHeldOut)
	conn := margin("CONNECTOR", turnConnectorHeldOut)
	self := margin("SELF", turnInspectionSelfContainedHeldOut)
	t.Logf("INSPECTION n=%d min=%+.4f max=%+.4f", len(insp), insp[0], insp[len(insp)-1])
	t.Logf("CONNECTOR  n=%d min=%+.4f max=%+.4f", len(conn), conn[0], conn[len(conn)-1])
	t.Logf("SELF       n=%d min=%+.4f max=%+.4f", len(self), self[0], self[len(self)-1])

	for i, m := range insp {
		if m < TurnInspectionThreshold {
			t.Errorf("held-out inspection turn %d below TurnInspectionThreshold (%.4f < %.4f): it would lose the inspection path", i, m, TurnInspectionThreshold)
		}
	}
	for i, m := range conn {
		if m >= TurnInspectionThreshold {
			t.Errorf("held-out connector turn %d crossed TurnInspectionThreshold (%.4f >= %.4f): a mail or calendar turn would search the filesystem (KOP-402)", i, m, TurnInspectionThreshold)
		}
	}
	for i, m := range self {
		if m >= TurnInspectionThreshold {
			t.Errorf("held-out self-contained turn %d crossed TurnInspectionThreshold (%.4f >= %.4f): it would get an inspection-evidence obligation", i, m, TurnInspectionThreshold)
		}
	}
}
