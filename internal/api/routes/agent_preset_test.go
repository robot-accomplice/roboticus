package routes

import (
	"reflect"
	"testing"

	"roboticus/internal/pipeline"
)

// dry_run is the only way a caller reaches the side-effect-free test preset. If the mapping
// broke, a dry run would silently run with the full tool surface and could act for real.
func TestAgentMessagePresetDryRunSelectsTestPreset(t *testing.T) {
	if got := agentMessagePreset(agentMessageRequest{DryRun: true}); !reflect.DeepEqual(got, pipeline.PresetTest()) {
		t.Fatal("dry_run request must run on pipeline.PresetTest")
	}
	if got := agentMessagePreset(agentMessageRequest{}); !reflect.DeepEqual(got, pipeline.PresetAPI()) {
		t.Fatal("request without dry_run must run on pipeline.PresetAPI")
	}
}
