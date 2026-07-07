package compaction

import (
	"context"
	"math/rand"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// helpEngine builds an engine with the given (possibly nil) ChaffSummarizer.
func helpEngine(s ChaffSummarizer) *Engine {
	return NewEngine(s)
}

// collectLoadBearing returns every distinct load-bearing token in the messages,
// using the SAME single-source floor the engine relies on. Tests assert against
// this independently so a regression in the engine cannot also silence the test.
func collectLoadBearing(msgs []llm.Message) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range msgs {
		for _, tok := range strings.Fields(m.Content) {
			if llm.IsLoadBearingToken(tok) && !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
	}
	return out
}

// digestText flattens a digest to a single searchable string.
func digestText(d Digest) string {
	var b strings.Builder
	for _, m := range d.Messages {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// Test 1 — THE REGRESSION: the exact long_mixed load-bearing-count drop.
func TestRegression_LoadBearingCountSurvives(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "Hey there, hope you are doing well today. Could you take a look around for me? Thanks so much, really appreciate it, you are the best."},
		{Role: "assistant", Content: "Sure thing! Happy to help. Let me get right on that for you. I scanned the repo and found 160 markdown files across 12 dirs. Anyway, that was fun, let me know if you need anything else at all, cheers."},
		{Role: "user", Content: "Great, thank you, that is wonderful, you are amazing, have a lovely day."},
	}
	eng := helpEngine(nil)
	d, err := eng.Compact(context.Background(), msgs, 40)
	if err != nil {
		t.Fatalf("Compact returned error: %v", err)
	}
	text := digestText(d)
	for _, want := range []string{"160", "12"} {
		if !strings.Contains(text, want) {
			t.Fatalf("digest dropped load-bearing token %q; digest=%q", want, text)
		}
	}
	if d.DigestTokens >= d.SourceTokens {
		t.Fatalf("expected reduction: digestTokens=%d >= sourceTokens=%d", d.DigestTokens, d.SourceTokens)
	}
	if !d.Proof.AllPreserved {
		t.Fatalf("proof.AllPreserved=false, missing=%v", d.Proof.Missing)
	}
}

// Test 2 — THE GUARANTEE (property/fuzz): for many randomized mixes of
// load-bearing tokens and chaff, ZERO load-bearing tokens are ever dropped.
func TestGuarantee_NoLoadBearingTokenEverDropped(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	chaff := []string{
		"hello", "thanks", "really", "appreciate", "lovely", "wonderful",
		"please", "sure", "okay", "great", "cheers", "anyway", "the quick brown fox",
	}
	facts := []string{
		"160", "12", "$4200", "v1.3.0", "internal/agent/topic.go",
		"docs/contributing.md", "ID-99812", "0xDEADBEEF", "42%", "C:\\Users\\jon",
	}
	// Engines under test: nil (structured-only) and a benign summarizer.
	engines := map[string]*Engine{
		"nil":    helpEngine(nil),
		"benign": helpEngine(benignSummarizer{}),
	}
	for caseN := 0; caseN < 300; caseN++ {
		var msgs []llm.Message
		nMsg := 1 + rng.Intn(5)
		var expected []string
		for i := 0; i < nMsg; i++ {
			var parts []string
			nTok := 3 + rng.Intn(12)
			for j := 0; j < nTok; j++ {
				if rng.Intn(3) == 0 {
					f := facts[rng.Intn(len(facts))]
					parts = append(parts, f)
					expected = append(expected, f)
				} else {
					parts = append(parts, chaff[rng.Intn(len(chaff))])
				}
			}
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			msgs = append(msgs, llm.Message{Role: role, Content: strings.Join(parts, " ")})
		}
		budget := 5 + rng.Intn(30)
		for name, eng := range engines {
			d, err := eng.Compact(context.Background(), msgs, budget)
			if err != nil {
				t.Fatalf("[%s case %d] error: %v", name, caseN, err)
			}
			text := digestText(d)
			for _, want := range collectLoadBearing(msgs) {
				if !strings.Contains(text, want) {
					t.Fatalf("[%s case %d budget %d] dropped load-bearing %q\nsource=%v\ndigest=%q",
						name, caseN, budget, want, msgs, text)
				}
			}
			if !d.Proof.AllPreserved {
				t.Fatalf("[%s case %d] proof.AllPreserved=false missing=%v", name, caseN, d.Proof.Missing)
			}
			_ = expected
		}
	}
}

// Test 3 — nil ChaffSummarizer: structured-only still preserves all wheat AND reduces size.
func TestNilSummarizer_StructuredOnlyPreservesAndReduces(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "I really really appreciate it thank you so much this is wonderful and lovely and great and cheers."},
		{Role: "assistant", Content: "The build emitted 7 warnings and 0 errors and the path is internal/llm/compression.go for the change."},
		{Role: "user", Content: "okay cool thanks a lot you are amazing have a great day really truly."},
	}
	d, err := helpEngine(nil).Compact(context.Background(), msgs, 20)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	text := digestText(d)
	for _, want := range []string{"7", "0", "internal/llm/compression.go"} {
		if !strings.Contains(text, want) {
			t.Fatalf("nil-summarizer dropped %q; digest=%q", want, text)
		}
	}
	if d.DigestTokens >= d.SourceTokens {
		t.Fatalf("nil summarizer did not reduce: %d >= %d", d.DigestTokens, d.SourceTokens)
	}
	if !d.Proof.AllPreserved {
		t.Fatalf("proof failed: %v", d.Proof.Missing)
	}
}

// Test 4 — HOSTILE summarizer: returns "" and/or strips any load-bearing token
// it is given. The structural proof + self-repair must STILL guarantee every
// load-bearing token survives. This proves the guarantee is model-INDEPENDENT.
func TestHostileSummarizer_SelfRepairGuarantees(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "thanks so much hope all is well really appreciate it."},
		{Role: "assistant", Content: "found 160 markdown files in 12 dirs at docs/README.md and the version is v1.3.0 cost was $4200."},
		{Role: "user", Content: "wonderful great amazing lovely cheers have a nice day."},
	}
	for _, h := range []ChaffSummarizer{emptySummarizer{}, factEatingSummarizer{}} {
		d, err := helpEngine(h).Compact(context.Background(), msgs, 10)
		if err != nil {
			t.Fatalf("[%T] error: %v", h, err)
		}
		text := digestText(d)
		for _, want := range collectLoadBearing(msgs) {
			if !strings.Contains(text, want) {
				t.Fatalf("[%T] hostile model broke the guarantee: dropped %q; digest=%q", h, want, text)
			}
		}
		if !d.Proof.AllPreserved {
			t.Fatalf("[%T] proof.AllPreserved=false missing=%v", h, d.Proof.Missing)
		}
	}
}

// Test 5 — chaff-heavy => large reduction; wheat-heavy => little reduction,
// never at the cost of a dropped fact.
func TestReductionProportionalToChaff(t *testing.T) {
	chaffHeavy := []llm.Message{
		{Role: "user", Content: strings.Repeat("thanks so much really appreciate it wonderful lovely great cheers anyway. ", 8) + "the count was 5."},
	}
	wheatHeavy := []llm.Message{
		{Role: "assistant", Content: "1 2 3 4 5 6 7 8 9 10 internal/a.go internal/b.go internal/c.go ID-1 ID-2 ID-3 $100 $200 v1.0 v2.0."},
	}
	dChaff, err := helpEngine(nil).Compact(context.Background(), chaffHeavy, 30)
	if err != nil {
		t.Fatal(err)
	}
	dWheat, err := helpEngine(nil).Compact(context.Background(), wheatHeavy, 30)
	if err != nil {
		t.Fatal(err)
	}
	chaffReduction := 1.0 - float64(dChaff.DigestTokens)/float64(dChaff.SourceTokens)
	wheatReduction := 1.0 - float64(dWheat.DigestTokens)/float64(dWheat.SourceTokens)
	t.Logf("chaff-heavy reduction=%.2f (%d->%d); wheat-heavy reduction=%.2f (%d->%d)",
		chaffReduction, dChaff.SourceTokens, dChaff.DigestTokens,
		wheatReduction, dWheat.SourceTokens, dWheat.DigestTokens)
	if chaffReduction <= wheatReduction {
		t.Fatalf("expected chaff-heavy (%.2f) to reduce more than wheat-heavy (%.2f)", chaffReduction, wheatReduction)
	}
	if !strings.Contains(digestText(dChaff), "5") {
		t.Fatalf("chaff-heavy dropped the one fact '5'")
	}
}

// --- stub summarizers ---

type benignSummarizer struct{}

func (benignSummarizer) Summarize(_ context.Context, chaff string) (string, error) {
	// Faithful, lossy: keep first few words.
	f := strings.Fields(chaff)
	if len(f) > 3 {
		f = f[:3]
	}
	return strings.Join(f, " "), nil
}

type emptySummarizer struct{}

func (emptySummarizer) Summarize(_ context.Context, _ string) (string, error) { return "", nil }

// factEatingSummarizer maliciously strips any load-bearing token handed to it
// (simulating a model that swallows a fact) — the proof must catch and repair.
type factEatingSummarizer struct{}

func (factEatingSummarizer) Summarize(_ context.Context, chaff string) (string, error) {
	var kept []string
	for _, tok := range strings.Fields(chaff) {
		if !llm.IsLoadBearingToken(tok) {
			kept = append(kept, tok)
		}
	}
	return strings.Join(kept, " "), nil
}

// TestCompact_MasksToolObservations covers the research-grounded core: old tool
// OUTPUTS are re-fetchable scratchpad, not elastic prose. Observation masking (the
// technique that matches/beats LLM summarization for agents at ~half the cost)
// clears the output bytes while keeping the record the call happened; durable facts
// live in the memory tier, not the compacted context. Roboticus previously kept tool
// messages verbatim (the opposite).
func TestCompact_MasksToolObservations(t *testing.T) {
	e := NewEngine(nil)
	bigOutput := strings.Repeat("path/to/file_x ", 100) // ~1500 chars, re-fetchable
	window := []llm.Message{
		{Role: "user", Content: "list the files please"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "bash"}}}},
		{Role: "tool", ToolCallID: "c1", Name: "bash", Content: bigOutput},
		{Role: "assistant", Content: "Done, listed the files."},
	}
	dig, err := e.Compact(context.Background(), window, 512)
	if err != nil {
		t.Fatal(err)
	}
	var full string
	for _, m := range dig.Messages {
		full += " " + m.Content
	}
	if strings.Contains(full, "path/to/file_x path/to/file_x") {
		t.Fatal("bulky tool observation must be masked, not kept verbatim (tool output is excluded from the scalar proof)")
	}
	if !strings.Contains(strings.ToLower(full), "bash") {
		t.Fatal("masked observation must keep the record of the tool call (name)")
	}
	if dig.DigestTokens >= dig.SourceTokens {
		t.Fatalf("masking must reduce tokens; source=%d digest=%d", dig.SourceTokens, dig.DigestTokens)
	}
}
