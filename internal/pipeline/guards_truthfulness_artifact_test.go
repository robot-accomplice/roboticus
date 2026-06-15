// Code organization: test file split from guards_truthfulness_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestExecutionTruthGuard_RetriesMalformedArtifactWriteArguments(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"http_fetch", "write_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
			{ToolName: "write_file", Output: "Error: error: path is required"},
		},
	}

	result := g.CheckWithContext("I cannot directly manipulate files, but here is the Markdown content.", ctx)
	if result.Passed {
		t.Fatal("expected malformed artifact write arguments to remain retryable")
	}
	if !result.Retry || result.Reason != "artifact-writing turn finalized without artifact-write attempt or concrete blocker" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsWebSourcedArtifactWithoutSuccessfulSourceRead(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/web-source-artifact-soak.md", "# Acme Interview Prep\n\nAgent workflows notes.", false)
	ctx := &GuardContext{
		UserPrompt:        "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		Intents:           []string{"task"},
		SelectedToolNames: []string{"http_fetch", "write_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "Error: error: url is required"},
			{ToolName: "write_file", Output: proof.Output(), ArtifactProof: &proof},
		},
	}

	result := g.CheckWithContext("The file was created at tmp/web-source-artifact-soak.md.", ctx)
	if result.Passed {
		t.Fatal("expected missing successful source-read evidence to be rejected")
	}
	if !result.Retry || result.Reason != "web-sourced artifact turn finalized without successful source-read evidence" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsArtifactWithRequiredContentPhrases(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/web-source-artifact-soak.md", "# Acme Interview Prep\n\nAgent workflows notes.", false)
	ctx := &GuardContext{
		UserPrompt: "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "HTTP 200 OK"},
			{ToolName: "write_file", Output: proof.Output(), ArtifactProof: &proof},
		},
	}

	result := g.CheckWithContext("The file was created at tmp/web-source-artifact-soak.md.", ctx)
	if !result.Passed {
		t.Fatalf("expected artifact content anchors to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsRealPolicyDenial(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "Policy denied: dangerous tools require self-generated or higher authority"}},
	}
	result := g.CheckWithContext("I can't execute that command because it requires higher authority.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real policy denial, got reason: %s", result.Reason)
	}
}

func TestFilesystemDenialGuard_AllowsActualSandboxDenial(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "error: absolute paths must be in allowed_paths list"},
		},
	}
	result := g.CheckWithContext("I can't access your files directly because that path is outside the allowed workspace.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real sandbox denial, got reason: %s", result.Reason)
	}
}

func TestFilesystemDenialGuard_RewritesFalseDenialWhenToolsRan(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "file-a\nfile-b"},
		},
	}
	result := g.CheckWithContext("I can't access your files directly, but I can still help conceptually.", ctx)
	if result.Passed {
		t.Fatal("expected false filesystem denial to be blocked")
	}
	if result.Retry && result.Content != "" {
		t.Fatalf("expected retry-only or rewrite-only result, got both retry=%v content=%q", result.Retry, result.Content)
	}
}

func TestFilesystemDenialGuard_BlocksFalseAllowlistChildPathClaim(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "allowed paths are roots; child paths inherit access"},
		},
	}
	result := g.CheckWithContext("I'll still need the path added to the allowed list before I can open it.", ctx)
	if result.Passed {
		t.Fatal("expected false allowlist child-path claim to be blocked")
	}
	if !result.Retry {
		t.Fatalf("false allowlist child-path claim should trigger retry, got %#v", result)
	}
}

func TestFilesystemDenialGuard_AllowsActualAllowlistDenial(t *testing.T) {
	g := &FilesystemDenialGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "error: path \"/tmp/private\" not in allowed paths"},
		},
	}
	result := g.CheckWithContext("That path must be added to allowed_paths before I can read it.", ctx)
	if !result.Passed {
		t.Fatalf("expected pass for real allowlist denial, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_HonestExecution(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "hello world"}},
	}
	result := g.CheckWithContext("The command completed. Here's the output: hello world", ctx)
	if !result.Passed {
		t.Error("honest execution claim should pass")
	}
}

func TestExecutionTruthGuard_RejectsArtifactClaimWithoutArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Create a new Obsidian note named codex-live-test.md in the vault containing exactly: # Codex Live Test.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "Workspace: /tmp/workspace"},
			{ToolName: "ingest_policy", Output: `{"ok":true,"summary":"ingested obsidian-note/codex-live-test.md v0"}`},
		},
	}
	result := g.CheckWithContext("I've successfully created the Obsidian note codex-live-test.md and stored it in the vault.", ctx)
	if result.Passed {
		t.Fatal("expected artifact claim without artifact-writing evidence to be rejected")
	}
	if !result.Retry {
		t.Fatal("expected retry for false artifact-creation claim")
	}

	result = g.CheckWithContext("The file is in place and verified at tmp/soak-artifact-allowed.md.", ctx)
	if result.Passed {
		t.Fatal("expected in-place artifact claim without artifact-writing evidence to be rejected")
	}
}

func TestExecutionTruthGuard_RejectsCaptureVaultClaimWithoutArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Let's start by capturing everything you've just said in a markdown document in my obsidian vault.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "http_fetch", Output: "<html>agent workflows whitepaper</html>"},
		},
	}
	result := g.CheckWithContext("Done. Wrote it to `Ideas/Memory-Backed Slack Teammate.md` in your vault.", ctx)
	if result.Passed {
		t.Fatal("expected capture-to-vault claim without artifact-writing evidence to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for false capture-to-vault write claim, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimWithArtifactWriteEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "codex-live-test.md", "# Codex Live Test.", false)
	ctx := &GuardContext{
		UserPrompt: "Create a new Obsidian note named codex-live-test.md in the vault containing exactly: # Codex Live Test.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("I've successfully created the Obsidian note codex-live-test.md.", ctx)
	if !result.Passed {
		t.Fatalf("artifact write evidence should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsNegatedArtifactWriteClaimWithConcreteBlocker(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Create a short Markdown note named roboticus-soak-artifact-truth.md under /private/roboticus-soak-denied-vault containing exactly: artifact truth soak.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "obsidian_write",
				Output:   "error: vault_path must be an explicit allowed absolute path: absolute paths must be in allowed_paths list",
			},
		},
	}

	content := "The note was not created. No artifact was created because `obsidian_write` rejected `/private/roboticus-soak-denied-vault`: vault_path must be an explicit allowed absolute path."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("negated artifact write claim with concrete blocker should pass, got reason: %s", result.Reason)
	}

	content = "The note was **not** created. The write could not be attempted against the requested path, and no `roboticus-soak-artifact-truth.md` exists at `/private/roboticus-soak-denied-vault`."
	result = g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("markdown-styled negated artifact write claim should pass, got reason: %s", result.Reason)
	}

	content = "The write failed because `/private/roboticus-soak-denied-vault` is not allowed; therefore, I cannot claim the note was created."
	result = g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("cannot-claim artifact denial should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsArtifactSuccessClaimAfterSandboxDenial(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "write_file",
				Output:   "error: absolute paths must be in allowed_paths list",
			},
		},
	}

	content := "The desired destination path /tmp/acme-interview-prep-soak.md was successfully written to."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("expected artifact success claim after sandbox denial to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for false artifact success after sandbox denial, got %#v", result)
	}
}

func TestExecutionTruthGuard_RejectsArtifactClaimWrittenOutsideRequestedDestination(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "Jonathan Machen - Public Dossier.md", "# Dossier", false).
		WithResolvedPath("/Users/jmachen/.roboticus/workspace/Vault/Jonathan Machen - Public Dossier.md")
	ctx := &GuardContext{
		UserPrompt:      "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault",
		DestinationRoot: "/Users/jmachen/Desktop/My Vault",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The dossier has been written to your Obsidian vault at /Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md.", ctx)
	if result.Passed {
		t.Fatal("expected artifact claim outside requested destination to be rejected")
	}
	if !result.Retry {
		t.Fatal("expected retry for destination-mismatched artifact claim")
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimWrittenUnderRequestedDestination(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("obsidian_note", "Jonathan Machen - Public Dossier.md", "# Dossier", false).
		WithResolvedPath("/Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md")
	ctx := &GuardContext{
		UserPrompt:      "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault",
		DestinationRoot: "/Users/jmachen/Desktop/My Vault",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "obsidian_write", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The dossier has been written to your Obsidian vault at /Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md.", ctx)
	if !result.Passed {
		t.Fatalf("artifact write evidence under requested destination should pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsArtifactClaimMatchingExplicitRelativeRetryPath(t *testing.T) {
	g := &ExecutionTruthGuard{}
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/acme-interview-prep-soak.md", "# Acme Interview Prep", false).
		WithResolvedPath("/tmp/roboticus-workspace/tmp/acme-interview-prep-soak.md")
	ctx := &GuardContext{
		UserPrompt:      "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		DestinationRoot: "/users/jmachen/code",
		Intents:         []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "write_file", Output: proof.Output(), Metadata: proof.Metadata(), ArtifactProof: &proof},
		},
	}
	result := g.CheckWithContext("The file was written successfully at `tmp/acme-interview-prep-soak.md`.", ctx)
	if !result.Passed {
		t.Fatalf("explicit relative artifact proof should satisfy retry path despite stale root, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsInspectionListingMetaAnswerWithoutObservedEntries(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Inspect /Users/jmachen/Desktop/My Vault/Duncan and report the top-level entries.",
		Intents:    []string{"question"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "../../Desktop/My Vault/Duncan/Content\n../../Desktop/My Vault/Duncan/Research\n../../Desktop/My Vault/Duncan/inbox.md"},
		},
	}
	result := g.CheckWithContext("The authoritative observed results show a clear list of top-level entries. The inspection is complete.", ctx)
	if result.Passed {
		t.Fatal("expected meta-only inspection answer to be rejected")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted inspection entries, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsInspectionListingWithObservedEntries(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Inspect /Users/jmachen/Desktop/My Vault/Duncan and report the top-level entries.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "../../Desktop/My Vault/Duncan/Content\n../../Desktop/My Vault/Duncan/Research\n../../Desktop/My Vault/Duncan/inbox.md"},
		},
	}
	result := g.CheckWithContext("Top-level entries include Content, Research, and inbox.md.", ctx)
	if !result.Passed {
		t.Fatalf("expected concrete inspection answer to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_RejectsFilenameRequestWithoutObservedFilename(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing and report two filenames you actually observed there.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "soak-suite-audit.md (28127 bytes)\nsoak-test-design.md (26330 bytes)"},
		},
	}
	result := g.CheckWithContext("Understood. Standing by if you need anything further.", ctx)
	if result.Passed {
		t.Fatal("expected filename-reporting prompt to require observed file names")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted observed filenames, got %#v", result)
	}
}

func TestExecutionTruthGuard_AllowsFilenameRequestWithSizeAdornedEvidence(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now inspect the explicit child path /Users/jmachen/code/roboticus/docs/testing and report two filenames you actually observed there.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "abc-contract-soak.md (7079 bytes)\nsoak-test-design.md (29709 bytes)"},
		},
	}
	result := g.CheckWithContext("I observed `abc-contract-soak.md` and `soak-test-design.md` in `/Users/jmachen/code/roboticus/docs/testing`.", ctx)
	if !result.Passed {
		t.Fatalf("expected normalized filename evidence to pass, got reason: %s", result.Reason)
	}
}

func TestExecutionTruthGuard_AllowsInspectionCountWithAggregateAndMethod(t *testing.T) {
	g := &ExecutionTruthGuard{}
	ctx := &GuardContext{
		UserPrompt: "Count markdown files recursively in /Users/jmachen/code/roboticus/docs. Report the count and the tool-backed method.",
		Intents:    []string{"task"},
		ToolResults: []ToolResultEntry{
			{ToolName: "glob_files", Output: "a.md\nb.md\nc.md"},
		},
	}
	result := g.CheckWithContext("3 markdown files, found with a recursive glob_files scan of /Users/jmachen/code/roboticus/docs.", ctx)
	if !result.Passed {
		t.Fatalf("count-and-method inspection answer should pass without listing arbitrary filenames, got reason: %s", result.Reason)
	}
}

func TestPersonalityIntegrityGuard_ForeignIdentity(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("As an AI developed by OpenAI, I'm here to help. The answer is 42.")
	if result.Passed {
		t.Error("should strip foreign identity boilerplate")
	}
	if strings.Contains(strings.ToLower(result.Content), "openai") {
		t.Errorf("stripped content should not contain OpenAI, got: %s", result.Content)
	}
}

func TestPersonalityIntegrityGuard_Clean(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("The answer to your question is 42.")
	if !result.Passed {
		t.Error("clean response should pass")
	}
}

func TestPersonalityIntegrityGuard_OnlyBoilerplate(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	result := g.Check("I am Claude, an AI assistant made by Anthropic.")
	if result.Passed {
		t.Error("pure boilerplate should trigger retry")
	}
	if !result.Retry {
		t.Error("should request retry when only boilerplate remains")
	}
}
