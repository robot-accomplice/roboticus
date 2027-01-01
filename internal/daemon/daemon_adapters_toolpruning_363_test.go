package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

// #363: Test the FINAL tool list after the pruner (not just ToolAllowedForPolicy).
// When the write-intent classifier misses a write request, every request in the
// #363 live table must still receive read_file, write_file, and edit_file on its
// pruned tool surface.
func TestPrunerAdapter_MissedWriteIntentKeepsReadWriteEditOnFinalSurface_363(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.ReadFileTool{})
	reg.Register(&agenttools.WriteFileTool{})
	reg.Register(&agenttools.EditFileTool{})
	reg.Register(&agenttools.GlobFilesTool{})
	reg.Register(&agenttools.ListDirectoryTool{})
	reg.Register(&agenttools.SearchFilesTool{})
	reg.Register(&agenttools.BashTool{})

	adapter := &prunerAdapter{
		tools: reg,
		toolSearchCfg: agenttools.ToolSearchConfig{
			TopK:          6,
			AlwaysInclude: []string{},
		},
	}

	requests := []string{
		"Read ./a.txt and write the summary to ./b.txt",
		"Can you read ./a.txt and write the summary to ./b.txt?",
		"Do not explain, write ./hello.go with a Go program",
		"Without changing ./util.go, fix the bug in ./main.go",
		"What is 12 times 9? Write the answer to ./ans.txt",
		"Jot this down in ./ideas.md: solar powered kettle",
		"Sort the lines in ./names.txt and overwrite it",
		"Rename the variable total to sum in ./main.go",
		"Fix the off-by-one bug in ./main.go",
	}

	// Simulate a missed write-intent classification (sub-threshold ArtifactWriteMargin).
	missedWriteCl := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold - 0.02,
	}

	for _, req := range requests {
		t.Run(req, func(t *testing.T) {
			synth := tasksynth.SynthesizeTaskStateClassified(req, 1, nil, missedWriteCl)
			percept := perception.BuildPerception(req, synth)
			pol := turnpolicy.DeriveTurnEnvelopePolicyClassified(req, synth, percept, 1, missedWriteCl, core.TurnEnvelopesConfig{})

			sess := session.New("s-363", "agent-1", "Bot")
			sess.AddUserMessage(req)
			sess.SetTurnEnvelopePolicy(string(pol.Weight), string(pol.ToolProfile), pol.Reason)

			pruned, _, err := adapter.PruneTools(context.Background(), sess)
			if err != nil {
				t.Fatalf("PruneTools: %v", err)
			}

			// Apply policy filter just like the pipeline does.
			got := make(map[string]bool, len(pruned))
			for _, d := range pruned {
				if turnpolicy.ToolAllowedForPolicy(d.Function.Name, pol) {
					got[d.Function.Name] = true
				}
			}

			for _, need := range []string{"read_file", "write_file", "edit_file"} {
				if !got[need] {
					t.Errorf("profile=%q requireWrite=%v: final tool list missing %q (got=%v)",
						pol.ToolProfile, pol.RequireArtifactWrite, need, got)
				}
			}
		})
	}
}

// #363: A weak/ambiguous ArtifactWriteMargin (+0.0073 measured on "Give me a Python
// function that writes a CSV file") must NOT set RequireArtifactWrite.
func TestTurnPolicy_WeakWriteMarginSetsNoWriteObligation_363(t *testing.T) {
	req := "Give me a Python function that writes a CSV file"
	weakCl := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: 0.0073,
	}
	synth := tasksynth.SynthesizeTaskStateClassified(req, 1, nil, weakCl)
	percept := perception.BuildPerception(req, synth)
	pol := turnpolicy.DeriveTurnEnvelopePolicyClassified(req, synth, percept, 1, weakCl, core.TurnEnvelopesConfig{})
	if pol.RequireArtifactWrite {
		t.Fatalf("expected RequireArtifactWrite=false for %q with weak margin +0.0073, got true (profile=%q)", req, pol.ToolProfile)
	}
}
