// Code organization: test file split from guards_behavioral_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
)

func TestTaskDeferralGuard_GenericToolUseRequiresActionToolEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Pick an enabled runtime tool relevant to security and use it.",
		SelectedToolNames: []string{"list-available-skills", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "ClawdStrike: security analysis"},
		},
	}
	result := g.CheckWithContext("ClawdStrike is the relevant tool. Please confirm if you want me to run it.", ctx)
	if result.Passed {
		t.Fatal("tool-use prompt should reject skill discovery without action-tool evidence")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsRuntimeInventoryEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "get_subagent_status", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "ghola: web retrieval"},
			{ToolName: "get_subagent_status", Output: "4 idle subagents"},
		},
	}
	result := g.CheckWithContext("I listed the tools and checked subagent status.", ctx)
	if result.Passed {
		t.Fatal("runtime inventory/status tools should not satisfy a generic use-a-tool request")
	}
}

func TestTaskDeferralGuard_GenericToolUseRequiresFinalObservedToolResult(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "inventory_projects"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "workspace skill catalog"},
			{ToolName: "inventory_projects", Output: `{"project_count":1,"projects":[{"name":"Vault"}]}`},
		},
	}
	result := g.CheckWithContext("I will randomly choose code-analysis-bug-hunting and proceed to use it.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject final answers that ignore the executed tool result")
	}
}

func TestTaskDeferralGuard_GenericToolUseAcceptsReportedObservedToolResult(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "inventory_projects"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "workspace skill catalog"},
			{ToolName: "inventory_projects", Output: `{"project_count":1,"projects":[{"name":"Vault"}]}`},
		},
	}
	result := g.CheckWithContext("I used inventory_projects to inspect the workspace project inventory and found one project: Vault.", ctx)
	if !result.Passed {
		t.Fatalf("reported non-inventory tool result should satisfy generic tool-use prompt, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_AgencyWrapperDoesNotRequireGenericToolDemonstrationProof(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt: strings.Join([]string{
			"Autonomous agency action approved by runtime policy.",
			"Execute only the bounded task below through the normal pipeline, tool, guard, verifier, telemetry, and finalization paths.",
			"If execution is blocked, report the concrete blocker instead of inventing completion.",
			"",
			"Candidate: Review stale high-priority task state and summarize the next safe step.",
			"Scope: memory",
			"Action class: summarize",
			"Policy disposition: execute_allowed",
			"Policy reason: proactive summary is within configured agency scope",
		}, "\n"),
		SelectedToolNames: []string{"search_memories", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "search_memories", Output: "task: review release readiness"},
		},
	}

	result := g.CheckWithContext("The stored evidence points to one safe next step: continue release-readiness validation.", ctx)
	if !result.Passed {
		t.Fatalf("agency wrapper should not require generic tool-demonstration proof, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsOpenEndedTailAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list_directory", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\ndocs/"},
		},
	}
	result := g.CheckWithContext("I used list_directory and found ARCHITECTURE.md and docs/. If you need more, let me know.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject open-ended follow-up offers after successful tool execution")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsFutureTenseFinalizationAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"read_file", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "Target docs dir set to /Users/operator/code/kopos/docs"},
		},
	}
	result := g.CheckWithContext("I used read_file and observed the target docs directory. I will finalize this task now.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject future-tense finalization after successful tool execution")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsConfirmToProceedAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"get_runtime_context", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "{}"},
			{ToolName: "glob_files", Output: "notes/a.txt\nnotes/b.txt"},
		},
	}
	result := g.CheckWithContext("I used glob_files and found notes/a.txt and notes/b.txt. To finalize the task properly, I must now select another tool. Please confirm if you want to proceed.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject confirmation tails after successful non-inventory tool execution")
	}
	if !result.Retry {
		t.Fatalf("expected retry for post-action confirmation tail, got %#v", result)
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsOpenEndedTailAfterToolError(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"read_file", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "error: failed to read file: open README.md: no such file or directory"},
		},
	}
	result := g.CheckWithContext("I used read_file, but README.md does not exist. If you need another tool, let me know.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject open-ended follow-up offers after concrete tool errors")
	}
}

func TestTaskDeferralGuard_ResolvedFolderScanRequiresInspectionEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Look in ~/Downloads and tell me the newest PDF file.",
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Should I use your default Downloads directory for this?", ctx)
	if result.Passed {
		t.Fatal("resolved folder scan should not ask for confirmation instead of using selected inspection tools")
	}
}

func TestTaskDeferralGuard_FileExistenceCheckAllowsReadEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Check whether /Users/operator/code/kopos/docs/testing/soak-suite-audit.md exists. Do the check now and report the observed result or a concrete blocker.",
		SelectedToolNames: []string{"read_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "# Soak Suite Audit"},
		},
	}
	result := g.CheckWithContext("The file exists: `/Users/operator/code/kopos/docs/testing/soak-suite-audit.md`.", ctx)
	if !result.Passed {
		t.Fatalf("file-existence read evidence should satisfy task deferral guard, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_FileExistenceCheckIsNotDeferralWhenToolContextIsUnavailable(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Check whether /Users/operator/code/kopos/docs/testing/soak-suite-audit.md exists. Do the check now and report the observed result or a concrete blocker.",
		SelectedToolNames: []string{"read_file"},
	}
	result := g.CheckWithContext("The file exists: `/Users/operator/code/kopos/docs/testing/soak-suite-audit.md`.", ctx)
	if !result.Passed {
		t.Fatalf("file-existence result is not a deferral even when proof is evaluated elsewhere, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_DownloadsFolderAliasRequiresInspectionEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now look in my Downloads folder",
		// The embedder inspection head decided this turn at decomposition.
		TurnLeansInspection: true,
		SelectedToolNames:   []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Could you please confirm the exact path to your Downloads folder?", ctx)
	if result.Passed {
		t.Fatal("allowed common-folder alias should require inspection evidence instead of confirmation")
	}
}

func TestTaskDeferralGuard_RejectsPartialArchitectureReviewAsNextSteps(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Please review all of the subdirectories associated with the project at ~/code/kopos and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation.",
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\narchitecture_rules.md\ncmd\ninternal\ndocs"},
		},
	}
	result := g.CheckWithContext(`I located the architecture documentation files: ARCHITECTURE.md and architecture_rules.md.

Next steps will involve reading these documents and comparing their content to the corresponding code implementations to evaluate alignment.

Please confirm if you'd like me to proceed.`, ctx)
	if result.Passed {
		t.Fatal("multi-step architecture review should not finalize after locating files and defer the requested read/compare work")
	}
	if !result.Retry {
		t.Fatalf("expected retry for partial architecture review deferral, got %#v", result)
	}
}

func TestTaskDeferralGuard_RejectsArchitectureReviewWithoutCodeEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Please review all of the subdirectories associated with the project at ~/code/kopos and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation.",
		SelectedToolNames: []string{"list_directory", "read_file"},
		ToolResults: []ToolResultEntry{
			{
				ToolName:   "list_directory",
				Output:     "ARCHITECTURE.md\ncmd\ninternal\ndocs",
				Inspection: &agenttools.InspectionProof{ProofType: "inspection_result", Path: "/Users/operator/code/kopos", Count: 20},
			},
			{
				ToolName: "read_file",
				Output:   "# Kopos -- Architectural Principles\nConnector-Factory pattern...",
				ReadProof: &agenttools.ArtifactReadProof{
					ProofType:    "artifact_read",
					ArtifactKind: "workspace_file",
					Path:         "/Users/operator/code/kopos/ARCHITECTURE.md",
					Bytes:        9956,
				},
			},
		},
	}
	result := g.CheckWithContext(`The architectural documentation for the project has been located. It outlines several key architectural principles.

To properly assess the alignment between the architecture documentation and the actual code implementation, the following points should be analyzed:

- Pipeline Implementation: Review internal/pipeline/pipeline.go.
- Duplication Check: Inspect connectors and factories.

The next step would be to perform code inspections of relevant files and directories based on the plans outlined above.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass after reading only documentation and no code-side evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for missing code-side comparison evidence, got %#v", result)
	}

	result = g.CheckWithContext(`The architectural principles for the Kopos codebase outline several key guidelines that must be adhered to by contributors.

### Comparison with Code Implementation

- Separation of Concerns: Most connectors adhere to the outlined responsibilities, primarily parsing input and formatting output. Business logic remains isolated within factory functions, as evidenced in the internal/pipeline/pipeline.go file.
- Error Handling: The use of core.GobError demonstrates a consistent approach to error management across the codebase.

Overall, the Kopos project follows a well-defined architectural structure that aligns with the documentation.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass by claiming code comparison without code-side read proof")
	}

	result = g.CheckWithContext(`### Summary of Alignment Between Architecture Documentation and Code Implementation

#### Architecture Overview
The architecture documentation outlines several foundational principles and guidelines.

#### Code Implementation Review
Based on the principles stated in the architecture documentation, the code implementation should reflect these guidelines.

- Implementation of Connectors and Factories: Verify that connectors strictly handle inputs and outputs without incorporating business logic.
- Duplication Check: Examine the code for any repeated logic across connectors.

If you need a more detailed examination or specific code segments checked against the architecture principles, please let me know!`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass with generic code-review suggestions and only documentation read evidence")
	}

	result = g.CheckWithContext(`### Summary of the Alignment between Architecture Documentation and Code Implementation for the Kopos Project

#### Key Architectural Principles

1. **Connector-Factory Pattern**:
   - The architecture emphasizes a division between connectors and factories, with a central Unified Pipeline responsible for the request lifecycle.
   - **Alignment**: Check the implementation of the internal/pipeline/pipeline.go file to ensure that the pipeline stages are strictly adhered to the specified lifecycle stages outlined in the documentation.

### Next Steps
To finalize your evaluation, you should systematically:
1. Inspect relevant code files in the internal/pipeline directory and any connector implementations.
2. Document findings of compliance and deviations regarding the outlined architecture principles.
3. Provide a specific review report indicating areas of alignment and divergence.

If you prefer me to automatically run further inspection of mentioned files or provide specific code samples, please confirm, and I can proceed with that.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should reject the live generic alignment/next-steps response without code-side read proof")
	}
}
