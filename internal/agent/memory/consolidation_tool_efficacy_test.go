package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// A tool's declared surface says what it is FOR. Only running it says whether it works, and how
// fast. That second fact is the whole reason this phase exists, and it was being discarded on every
// turn: ToolEvent carried per-tool success and duration into AnalyzeEpisode, and the summary kept
// only the tool NAMES plus a blended quality score, so which tool failed was unrecoverable.
func TestEpisodeSummary_KeepsPerToolOutcomeThroughTheJSONRoundTrip(t *testing.T) {
	summary := AnalyzeEpisode(EpisodeInput{
		UserContent: "record a tick for the quiet ticker",
		ToolEvents: []ToolEvent{
			{ToolName: "write_memory", Success: true, Duration: 400 * time.Millisecond},
			{ToolName: "http_fetch", Success: false, Duration: 9 * time.Second},
		},
	})
	if summary == nil {
		t.Fatal("AnalyzeEpisode returned nil for a turn that ran two tools")
	}

	var restored EpisodeSummary
	if err := json.Unmarshal([]byte(summary.JSON()), &restored); err != nil {
		t.Fatalf("episode summary did not round-trip: %v", err)
	}
	if len(restored.ToolOutcomes) != 2 {
		t.Fatalf("per-tool outcomes lost in storage: got %d, want 2", len(restored.ToolOutcomes))
	}

	byTool := map[string]EpisodeToolOutcome{}
	for _, oc := range restored.ToolOutcomes {
		byTool[oc.ToolName] = oc
	}
	if !byTool["write_memory"].Success {
		t.Error("the tool that worked is not recorded as having worked")
	}
	if byTool["http_fetch"].Success {
		t.Error("the tool that FAILED is recorded as having worked — the pairing is the whole signal")
	}
	if byTool["http_fetch"].DurationMs != 9000 {
		t.Errorf("duration lost: got %dms, want 9000", byTool["http_fetch"].DurationMs)
	}
}

// The promoted fact has to be usable by a model choosing a tool, which means it must name a
// preference and show what that preference rests on. A bare "prefer X" the agent cannot weigh is
// not knowledge, it is an instruction it has no grounds to override when the situation differs.
func TestRenderToolEfficacy_StatesThePreferenceAndItsEvidence(t *testing.T) {
	group := []efficacyEpisode{
		{id: "e1", goal: "record a tick", outcomes: []EpisodeToolOutcome{
			{ToolName: "write_memory", Success: true, DurationMs: 300},
			{ToolName: "http_fetch", Success: false, DurationMs: 8000},
		}},
		{id: "e2", goal: "note the run finished", outcomes: []EpisodeToolOutcome{
			{ToolName: "write_memory", Success: true, DurationMs: 500},
			{ToolName: "http_fetch", Success: false, DurationMs: 10000},
		}},
		{id: "e3", goal: "log a heartbeat", outcomes: []EpisodeToolOutcome{
			{ToolName: "write_memory", Success: true, DurationMs: 400},
		}},
	}

	tallies := tallyClusterTools(group)
	if len(tallies) < 2 {
		t.Fatalf("both tools should clear the comparison floor: got %d", len(tallies))
	}
	if tallies[0].tool != "write_memory" {
		t.Errorf("the tool that always worked is not ranked first: got %q", tallies[0].tool)
	}

	value := renderToolEfficacy("record a tick", tallies)
	if !strings.Contains(value, "Prefer write_memory over http_fetch") {
		t.Errorf("rendered fact does not state the preference: %q", value)
	}
	if !strings.Contains(value, "3/3") {
		t.Errorf("rendered fact does not show the evidence behind the preference: %q", value)
	}
	if !strings.Contains(value, "never worked") {
		t.Errorf("a tool that failed every time should say so plainly: %q", value)
	}
}

// A tool that ran once is not a track record. Promoting off one observation turns a fluke into
// standing guidance that steers every later turn away from a tool that may be fine.
func TestTallyClusterTools_IgnoresToolsBelowTheEvidenceFloor(t *testing.T) {
	group := []efficacyEpisode{
		{id: "e1", goal: "g", outcomes: []EpisodeToolOutcome{{ToolName: "seen_once", Success: false, DurationMs: 10}}},
		{id: "e2", goal: "g", outcomes: []EpisodeToolOutcome{{ToolName: "seen_twice", Success: true, DurationMs: 10}}},
		{id: "e3", goal: "g", outcomes: []EpisodeToolOutcome{{ToolName: "seen_twice", Success: true, DurationMs: 10}}},
	}
	for _, tally := range tallyClusterTools(group) {
		if tally.tool == "seen_once" {
			t.Fatal("a tool observed once was promoted into standing tool-choice guidance")
		}
	}
}

// Grouping is by meaning, not by matching goal text. Two cron runs that both mean "record a tick"
// almost never share a phrase, so a string key yields one singleton group per episode and nothing
// ever reaches a support threshold: the data would be captured and still never learned.
func TestClusterEfficacyEpisodes_GroupsGoalsThatMeanTheSameThing(t *testing.T) {
	// Near-identical vectors for the two recording goals; an orthogonal one for the outlier.
	vecs := map[string][]float32{
		"record a tick":         {1, 0, 0},
		"note the run finished": {0.99, 0.14, 0},
		"log a heartbeat":       {0.98, 0.19, 0},
		"book a flight":         {0, 0, 1},
	}
	episodes := []efficacyEpisode{
		{id: "e1", goal: "record a tick", outcomes: []EpisodeToolOutcome{{ToolName: "write_memory", Success: true}}},
		{id: "e2", goal: "note the run finished", outcomes: []EpisodeToolOutcome{{ToolName: "write_memory", Success: true}}},
		{id: "e3", goal: "log a heartbeat", outcomes: []EpisodeToolOutcome{{ToolName: "write_memory", Success: true}}},
		{id: "e4", goal: "book a flight", outcomes: []EpisodeToolOutcome{{ToolName: "browser_click", Success: true}}},
	}

	groups := clusterEfficacyEpisodes(context.Background(), fakeEmbedder{vecs: vecs}, episodes, toolEfficacyClusterThreshold, MinToolEfficacySupport)
	if len(groups) != 1 {
		t.Fatalf("expected exactly one cluster to clear the support floor, got %d", len(groups))
	}
	if len(groups[0]) != 3 {
		t.Fatalf("the three recording goals should group together: got %d members", len(groups[0]))
	}
	for _, ep := range groups[0] {
		if ep.goal == "book a flight" {
			t.Error("an unrelated goal was pulled into the recording cluster")
		}
	}
}

type fakeEmbedder struct{ vecs map[string][]float32 }

func (f fakeEmbedder) Embed(_ context.Context, texts []string, _ llm.EmbedTask) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = f.vecs[t]
	}
	return out, nil
}
