//go:build soak

package pipeline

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

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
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

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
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
// the looksLikeSchedulingTask markers ("cron", "schedule ", "reminder",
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

func TestTurnSchedulingVsWebCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	tc := NewTurnClassifier(ec)

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			out = append(out, tc.Classify(ctx, s).SchedulingVsWebMargin)
		}
		sort.Float64s(out)
		return out
	}
	sched := margin(turnSchedulingHeldOut)
	web := margin(turnLiveWebHeldOut)

	t.Logf("SCHEDULING n=%d  min=%+.4f max=%+.4f", len(sched), sched[0], sched[len(sched)-1])
	t.Logf("LIVE_WEB   n=%d  min=%+.4f max=%+.4f", len(web), web[0], web[len(web)-1])
	t.Logf("SEPARATION: sched.min=%+.4f web.max=%+.4f gap=%+.4f", sched[0], web[len(web)-1], sched[0]-web[len(web)-1])

	// Regression guards at the shipped threshold.
	for i, m := range sched {
		if m < TurnSchedulingThreshold {
			t.Errorf("held-out marker-less scheduler turn %d below TurnSchedulingThreshold (%.4f < %.4f) — would lose the scheduling profile/tie-break", i, m, TurnSchedulingThreshold)
		}
	}
	for i, m := range web {
		if m >= TurnSchedulingThreshold {
			t.Errorf("held-out live-web turn %d crossed TurnSchedulingThreshold (%.4f >= %.4f) — web request would be hijacked to the scheduling profile", i, m, TurnSchedulingThreshold)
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

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	tc := NewTurnClassifier(ec)

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			out = append(out, tc.Classify(ctx, s).RequiresToolMargin)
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
}
