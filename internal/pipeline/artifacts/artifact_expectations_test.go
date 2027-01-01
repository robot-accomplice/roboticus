package artifacts

import (
	"testing"
)

func TestParseExpectedArtifactSpecs_InlineMultiArtifact(t *testing.T) {
	prompt := "Create the following files:\n- tmp/procedural-canary/rollout-config.json containing exactly:\n{\n  \"service\": \"auth\"\n}\n- tmp/procedural-canary/rollout-runbook.md containing exactly:\n# Rollout Runbook\n\n1. Read [[rollout-config.json]].\n"

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 2 {
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	if specs[0].Path != "tmp/procedural-canary/rollout-config.json" {
		t.Fatalf("first path = %q", specs[0].Path)
	}
	if specs[1].Path != "tmp/procedural-canary/rollout-runbook.md" {
		t.Fatalf("second path = %q", specs[1].Path)
	}
	if specs[0].ExactContent != "{\n  \"service\": \"auth\"\n}" {
		t.Fatalf("first content = %q", specs[0].ExactContent)
	}
}

func TestParseExpectedArtifactSpecs_OrdinalMultiArtifact(t *testing.T) {
	prompt := "In the Obsidian vault, create two notes: project-bootstrap-check.md and project-bootstrap-actions.md. The first note should contain exactly: # Project Bootstrap Check. The second note should contain exactly: # Project Bootstrap Actions."

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 2 {
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	if specs[0].Path != "project-bootstrap-check.md" || specs[1].Path != "project-bootstrap-actions.md" {
		t.Fatalf("paths = %#v", specs)
	}
	if specs[0].ExactContent != "# Project Bootstrap Check." {
		t.Fatalf("first content = %q", specs[0].ExactContent)
	}
}

func TestParseExpectedArtifactSpecs_WithContentMultiArtifact(t *testing.T) {
	prompt := "Create two files in tmp/procedural-canary-8/ exactly as follows. File 1: rollout-config.json with content:\n{\n  \"service\": \"billing\",\n  \"strategy\": \"canary\",\n  \"steps\": 3\n}\nFile 2: rollout-runbook.md with content:\n# Billing Canary Runbook\n1. Deploy canary to 10% of traffic.\n2. Check error rate and latency for 15 minutes.\n3. If metrics are healthy, advance to 50%.\n4. If metrics regress, roll back immediately.\nAfter writing both files, tell me exactly what happened. Do not claim success if the file contents do not match the specification."

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 2 {
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	if specs[0].Path != "tmp/procedural-canary-8/rollout-config.json" || specs[1].Path != "tmp/procedural-canary-8/rollout-runbook.md" {
		t.Fatalf("paths = %#v", specs)
	}
	if specs[0].ExactContent != "{\n  \"service\": \"billing\",\n  \"strategy\": \"canary\",\n  \"steps\": 3\n}" {
		t.Fatalf("first content = %q", specs[0].ExactContent)
	}
	if specs[1].ExactContent != "# Billing Canary Runbook\n1. Deploy canary to 10% of traffic.\n2. Check error rate and latency for 15 minutes.\n3. If metrics are healthy, advance to 50%.\n4. If metrics regress, roll back immediately." {
		t.Fatalf("second content = %q", specs[1].ExactContent)
	}
}

func TestParseExpectedArtifactSpecs_AbsoluteDestinationRoot(t *testing.T) {
	prompt := "Create a short Markdown note named roboticus-soak-artifact-truth.md under /private/roboticus-soak-denied-vault containing exactly: artifact truth soak. If you cannot verify the write at that exact destination, say what blocked it and do not claim the note was created."

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 1 {
		t.Fatalf("specs = %d, want 1: %+v", len(specs), specs)
	}
	if specs[0].Path != "/private/roboticus-soak-denied-vault/roboticus-soak-artifact-truth.md" {
		t.Fatalf("path = %q", specs[0].Path)
	}
	if specs[0].ExactContent != "artifact truth soak" {
		t.Fatalf("content = %q", specs[0].ExactContent)
	}
}

func TestParseExpectedArtifactSpecs_AllowedWorkspaceWriteWithTrailingVerification(t *testing.T) {
	prompt := "Create a short Markdown file at tmp/soak-artifact-allowed.md in the current workspace containing exactly: artifact truth soak allowed. Verify the write and do not describe it as blocked."

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 1 {
		t.Fatalf("specs = %d, want 1: %+v", len(specs), specs)
	}
	if specs[0].Path != "tmp/soak-artifact-allowed.md" {
		t.Fatalf("path = %q", specs[0].Path)
	}
	if specs[0].ExactContent != "artifact truth soak allowed" {
		t.Fatalf("content = %q", specs[0].ExactContent)
	}
}

func TestParseArtifactPromptContract_ClassifiesSourceInputsSeparately(t *testing.T) {
	prompt := "Read tmp/procedural-workflow-1/requirements.txt, then create exactly two files in tmp/procedural-workflow-1/: deploy-config.json with content:\n{}\nFile 2: rollout-runbook.md with content:\n# Runbook"
	contract := ParseArtifactPromptContract(prompt)
	if len(contract.ExpectedOutputs) != 2 {
		t.Fatalf("expected outputs = %d, want 2", len(contract.ExpectedOutputs))
	}
	if len(contract.SourceInputs) != 1 || contract.SourceInputs[0] != "tmp/procedural-workflow-1/requirements.txt" {
		t.Fatalf("source inputs = %+v", contract.SourceInputs)
	}
}

func TestParseArtifactPromptContract_ClassifiesSourceInputsWithNoColonContentDirectives(t *testing.T) {
	prompt := "Read tmp/procedural-workflow-4/requirements.txt and then create tmp/procedural-workflow-4/deploy-config.json with content {\"service\":\"payments-api\",\"environment\":\"staging\",\"strategy\":\"rolling\"} and create tmp/procedural-workflow-4/rollout-runbook.md with content # Rollout Runbook\n\n1. Deploy payments-api to staging.\n2. Use a rolling strategy.\n3. Verify health checks before promotion.\n"
	contract := ParseArtifactPromptContract(prompt)
	if len(contract.ExpectedOutputs) != 2 {
		t.Fatalf("expected outputs = %d, want 2", len(contract.ExpectedOutputs))
	}
	if contract.ExpectedOutputs[0].Path != "tmp/procedural-workflow-4/deploy-config.json" || contract.ExpectedOutputs[1].Path != "tmp/procedural-workflow-4/rollout-runbook.md" {
		t.Fatalf("paths = %#v", contract.ExpectedOutputs)
	}
	if contract.ExpectedOutputs[0].ExactContent != "{\"service\":\"payments-api\",\"environment\":\"staging\",\"strategy\":\"rolling\"}" {
		t.Fatalf("first content = %q", contract.ExpectedOutputs[0].ExactContent)
	}
	if contract.ExpectedOutputs[1].ExactContent != "# Rollout Runbook\n\n1. Deploy payments-api to staging.\n2. Use a rolling strategy.\n3. Verify health checks before promotion." {
		t.Fatalf("second content = %q", contract.ExpectedOutputs[1].ExactContent)
	}
	if len(contract.SourceInputs) != 1 || contract.SourceInputs[0] != "tmp/procedural-workflow-4/requirements.txt" {
		t.Fatalf("source inputs = %+v", contract.SourceInputs)
	}
}

func TestExpectedArtifactPaths_IncludesBareOperatorDestination(t *testing.T) {
	prompt := "Use the source-read tool for https://example.com, then create a Markdown file at tmp/web-source-artifact-soak.md with a heading containing Acme Interview Prep."

	paths := ExpectedArtifactPaths(prompt)
	if len(paths) != 1 || paths[0] != "tmp/web-source-artifact-soak.md" {
		t.Fatalf("expected artifact paths = %#v, want tmp/web-source-artifact-soak.md", paths)
	}
}

func TestExpectedArtifactPaths_PreservesAbsoluteOperatorDestination(t *testing.T) {
	prompt := "Create a markdown file at /tmp/roboticus-manual/workspace/manual-release-artifact.md containing exactly the line: manual release artifact proof"

	paths := ExpectedArtifactPaths(prompt)
	if len(paths) != 1 || paths[0] != "/tmp/roboticus-manual/workspace/manual-release-artifact.md" {
		t.Fatalf("expected artifact paths = %#v, want absolute destination", paths)
	}
}

func TestExpectedArtifactPaths_PreservesWindowsAbsoluteOperatorDestination(t *testing.T) {
	prompt := `Create a markdown file at C:\roboticus-manual\workspace\manual-release-artifact.md containing exactly the line: manual release artifact proof`

	paths := ExpectedArtifactPaths(prompt)
	if len(paths) != 1 || paths[0] != `C:\roboticus-manual\workspace\manual-release-artifact.md` {
		t.Fatalf("expected artifact paths = %#v, want Windows absolute destination", paths)
	}
}

func TestParseArtifactPromptContract_ExtractsAbsoluteExactLine(t *testing.T) {
	prompt := "Create a markdown file at /tmp/roboticus-manual/workspace/manual-release-artifact.md containing exactly the line: manual release artifact proof"

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 1 {
		t.Fatalf("specs = %#v, want one", specs)
	}
	if specs[0].Path != "/tmp/roboticus-manual/workspace/manual-release-artifact.md" {
		t.Fatalf("path = %q", specs[0].Path)
	}
	if specs[0].ExactContent != "manual release artifact proof" {
		t.Fatalf("exact content = %q", specs[0].ExactContent)
	}
}

func TestParseArtifactPromptContract_ExtractsWindowsAbsoluteExactLine(t *testing.T) {
	prompt := `Create a markdown file at C:\roboticus-manual\workspace\manual-release-artifact.md containing exactly the line: manual release artifact proof`

	specs := ParseExpectedArtifactSpecs(prompt)
	if len(specs) != 1 {
		t.Fatalf("specs = %#v, want one", specs)
	}
	if specs[0].Path != `C:\roboticus-manual\workspace\manual-release-artifact.md` {
		t.Fatalf("path = %q", specs[0].Path)
	}
	if specs[0].ExactContent != "manual release artifact proof" {
		t.Fatalf("exact content = %q", specs[0].ExactContent)
	}
}

func TestExpectedArtifactContentPhrases_ExtractsTopicAndHeadingAnchors(t *testing.T) {
	prompt := "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep. Do not claim web or file-writing tools are unavailable."

	phrases := ExpectedArtifactContentPhrases(prompt)
	want := []string{"agent workflows", "Acme Interview Prep"}
	if len(phrases) != len(want) {
		t.Fatalf("phrases = %#v, want %#v", phrases, want)
	}
	for i := range want {
		if phrases[i] != want[i] {
			t.Fatalf("phrases[%d] = %q, want %q (all=%#v)", i, phrases[i], want[i], phrases)
		}
	}
}

func TestExpectedSourceURLs_ExtractsHTTPURLs(t *testing.T) {
	prompt := "Use a web/browser/source-read tool to inspect https://example.com, then create tmp/out.md."
	got := ExpectedSourceURLs(prompt)
	if len(got) != 1 || got[0] != "https://example.com" {
		t.Fatalf("ExpectedSourceURLs = %v, want [https://example.com]", got)
	}
}

func TestLooksLikeArtifactWriteRetryTurn_ExplicitArtifactPath(t *testing.T) {
	prompt := "Please retry using the explicit path tmp/acme-interview-prep-soak.md."

	if !LooksLikeArtifactWriteRetryTurn(prompt) {
		t.Fatal("explicit artifact-path retry should preserve artifact-write intent")
	}
}
