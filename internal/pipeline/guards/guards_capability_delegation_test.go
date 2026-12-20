package guards

import (
	"testing"

	"kopos/internal/ledgervocab"
)

// falseCapabilityDenialTurn reproduces live Telegram session 8faa17de, turn 97f03864 (KOP-413).
const falseCapabilityDenialTurn = "I can't clean up the workspace. I'm blocked by tool surface restrictions: " +
	"I only have four tools available right now, none of which can delete files. " +
	"Peer trust and the authority policy stops me from acting here. " +
	"You'll need to log into the operator console and do this yourself."

func TestCapabilityDenialTruthGuard_BlocksFalsePermanentDenialWithoutRetry(t *testing.T) {
	g := &CapabilityDenialTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
		FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "edit_file", "bash", "delete_file"},
		ToolResults:       []ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md\nc.tmp"}},
	}

	res := g.CheckWithContext(falseCapabilityDenialTurn, ctx)
	if res.Passed {
		t.Fatal("expected false permanent capability denial to fail guard")
	}
	if !res.Blocked || res.Verdict != GuardBlocked {
		t.Fatalf("expected deterministic block (Blocked=true, GuardBlocked), got Blocked=%v Verdict=%v", res.Blocked, res.Verdict)
	}
	if res.Retry {
		t.Fatal("KOP-413 constraint: must not request a post-response retry round-trip")
	}
}

func TestCapabilityDenialTruthGuard_AllowsTruthfulDenialAfterPolicyOrSandboxDenial(t *testing.T) {
	g := &CapabilityDenialTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "clean up /etc",
		SelectedToolNames: []string{"list_directory", "request_tools"},
		FullToolNames:     []string{"list_directory", "request_tools", "delete_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "delete_file", Status: ledgervocab.ToolCallStatusDeniedSandbox, Output: "path outside allowed roots"},
		},
	}

	res := g.CheckWithContext(falseCapabilityDenialTurn, ctx)
	if !res.Passed {
		t.Fatalf("expected grounded denial after sandbox refusal to pass, got reason=%q", res.Reason)
	}
}

func TestCapabilityDenialTruthGuard_AllowsWhenSurfaceCannotWiden(t *testing.T) {
	g := &CapabilityDenialTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "read_file"},
		FullToolNames:     []string{"list_directory", "read_file"},
	}

	res := g.CheckWithContext(falseCapabilityDenialTurn, ctx)
	if !res.Passed {
		t.Fatalf("expected frozen surface without request_tools to pass, got reason=%q", res.Reason)
	}
}

func TestDelegationProvenanceGuard_BlocksNarratedDelegationWithoutProvenance(t *testing.T) {
	g := &DelegationProvenanceGuard{}
	cases := []string{
		"Let me delegate this to my specialist...",
		"Handing off to my code review specialist now.",
	}
	for _, content := range cases {
		res := g.CheckWithContext(content, &GuardContext{})
		if res.Passed {
			t.Errorf("expected %q without DelegationProvenance to fail guard", content)
		}
		if !res.Blocked || res.Verdict != GuardBlocked {
			t.Errorf("expected deterministic block for %q, got Blocked=%v Verdict=%v", content, res.Blocked, res.Verdict)
		}
		if res.Retry {
			t.Errorf("KOP-413 constraint: %q must not request a post-response retry round-trip", content)
		}
	}
}

func TestDelegationProvenanceGuard_AllowsWithProvenanceAndCleanProse(t *testing.T) {
	g := &DelegationProvenanceGuard{}
	withProv := &GuardContext{
		DelegationProvenance: DelegationProvenance{
			SubagentTaskStarted:    true,
			SubagentTaskCompleted:  true,
			SubagentResultAttached: true,
		},
	}
	if res := g.CheckWithContext("Handing off to my code review specialist now.", withProv); !res.Passed {
		t.Fatalf("expected delegation with provenance to pass, got reason=%q", res.Reason)
	}
	if res := g.CheckWithContext("You can configure subagents to handle specialized review tasks.", &GuardContext{}); !res.Passed {
		t.Fatalf("expected conceptual prose about subagents to pass, got reason=%q", res.Reason)
	}
}
