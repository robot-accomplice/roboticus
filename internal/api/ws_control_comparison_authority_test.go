package api

import (
	"os"
	"strings"
	"testing"
)

// The dashboard's control channel acts AS the operator, so an exercise it starts runs as a control
// surface. Before this it ran through the HTTP API's preset, at the API's Peer, while the CLI ran
// the same exercise at Operator. The behaviour of RunModelExercise with a given preset is pinned in
// routes (TestRunModelExercise_RunsTheCallersPreset); this pins which preset the channel passes.
func TestComparisonRunExercise_RunsAsControlSurface(t *testing.T) {
	src, err := os.ReadFile("ws_control_comparison.go")
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	if !strings.Contains(string(src), "routes.RunModelExercise(context.Background(), deps.Pipeline, pipeline.PresetBenchmarkControlSurface(),") {
		t.Fatal("the control channel's exercise must pass pipeline.PresetBenchmarkControlSurface() to RunModelExercise")
	}
}
