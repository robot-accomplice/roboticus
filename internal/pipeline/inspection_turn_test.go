package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func platformTestPath(parts ...string) string {
	root := string(filepath.Separator)
	if volume := filepath.VolumeName(os.TempDir()); volume != "" {
		root = volume + string(filepath.Separator)
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

func TestResolveInspectionTarget_DesktopVaultAlias(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	desktopVault := platformTestPath("Users", "operator", "Desktop", "My Vault")
	resolution := ResolveInspectionTarget(
		"Please give me the briefest summary you can of the contents of the vault on my Desktop",
		workspace,
		[]string{
			desktopVault,
			filepath.Join(workspace, "Vault"),
		},
	)

	if resolution.ClarificationRequired {
		t.Fatal("desktop vault alias should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != desktopVault {
		t.Fatalf("resolved paths = %v, want Desktop vault", resolution.ResolvedPaths)
	}
	if resolution.PromptSummary == "" {
		t.Fatal("resolved inspection target should produce a prompt summary")
	}
}

func TestResolveInspectionTarget_ExplicitAllowedPath(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	codeRoot := platformTestPath("Users", "operator", "code")
	resolution := ResolveInspectionTarget(
		"what about a list of the projects in "+codeRoot+" ?",
		workspace,
		[]string{
			platformTestPath("Users", "operator", "Desktop", "My Vault"),
			codeRoot,
		},
	)

	if resolution.ClarificationRequired {
		t.Fatal("explicit allowed path should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != codeRoot {
		t.Fatalf("resolved paths = %v, want %s", resolution.ResolvedPaths, codeRoot)
	}
}

func TestResolveInspectionTarget_PathClarificationFollowup(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	desktopVault := platformTestPath("Users", "operator", "Desktop", "My Vault")
	content := "are you sure about that? the vault in question is at " + strings.Replace(desktopVault, string(filepath.Separator)+"My Vault", " My Vault", 1)
	if !looksLikeFocusedInspectionTurn(content) {
		t.Fatal("path clarification follow-up should stay on focused inspection path")
	}
	resolution := ResolveInspectionTarget(
		content,
		workspace,
		[]string{
			desktopVault,
			filepath.Join(workspace, "Vault"),
		},
	)
	if resolution.ClarificationRequired {
		t.Fatal("path clarification follow-up should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != desktopVault {
		t.Fatalf("resolved paths = %v, want %s", resolution.ResolvedPaths, desktopVault)
	}
}

func TestResolveInspectionTarget_AmbiguousVaultRequestsClarification(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	resolution := ResolveInspectionTarget(
		"what's in the vault?",
		workspace,
		[]string{
			platformTestPath("Users", "operator", "Desktop", "My Vault"),
			filepath.Join(workspace, "Vault"),
		},
	)

	if !resolution.ClarificationRequired {
		t.Fatal("generic vault question should require clarification")
	}
	if resolution.PromptSummary == "" {
		t.Fatal("ambiguous inspection target should still produce a clarification summary")
	}
}

func TestResolveInspectionTarget_CodeFolderAlias(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	codeRoot := platformTestPath("Users", "operator", "code")
	content := "Duncan, what are the ten most recently update projects in my code folder?"
	if !looksLikeFocusedInspectionTurn(content) {
		t.Fatal("code folder inventory question should stay on focused inspection path")
	}
	resolution := ResolveInspectionTarget(
		content,
		workspace,
		[]string{
			platformTestPath("Users", "operator", "Desktop", "My Vault"),
			codeRoot,
		},
	)
	if resolution.ClarificationRequired {
		t.Fatal("code folder alias should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != codeRoot {
		t.Fatalf("resolved paths = %v, want %s", resolution.ResolvedPaths, codeRoot)
	}
}

func TestResolveInspectionTarget_TildeHomeAlias(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("UserHomeDir() failed: %v", err)
	}
	content := "give me the file distribution in the folder ~"
	if !looksLikeFocusedInspectionTurn(content) {
		t.Fatal("tilde home inspection should stay on focused inspection path")
	}
	resolution := ResolveInspectionTarget(
		content,
		platformTestPath("Users", "operator", ".kopos", "workspace"),
		[]string{
			platformTestPath("Users", "operator", "Desktop", "My Vault"),
			platformTestPath("Users", "operator", "code"),
			home,
		},
	)
	if resolution.ClarificationRequired {
		t.Fatal("tilde home alias should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != home {
		t.Fatalf("resolved paths = %v, want %q", resolution.ResolvedPaths, home)
	}
}

func TestResolveInspectionTarget_TildeProjectDoesNotSwallowTrailingProse(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("UserHomeDir() failed: %v", err)
	}
	want := filepath.Join(home, "code", "kopos")
	content := "Please review all of the subdirectories associated with the project at ~/code/kopos and try to locate the architecture documentation."
	if !looksLikeFocusedInspectionTurn(content) {
		t.Fatal("repo architecture review should stay on focused inspection path")
	}
	resolution := ResolveInspectionTarget(
		content,
		platformTestPath("Users", "operator", ".kopos", "workspace"),
		[]string{filepath.Join(home, "code")},
	)
	if resolution.ClarificationRequired {
		t.Fatal("tilde project path should resolve without clarification")
	}
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != want {
		t.Fatalf("resolved paths = %v, want %q", resolution.ResolvedPaths, want)
	}
	if strings.Contains(resolution.ResolvedPaths[0], " and ") {
		t.Fatalf("resolved path swallowed prose: %q", resolution.ResolvedPaths[0])
	}
}

func TestResolveInspectionTarget_ExplicitPathDoesNotSwallowTrailingReportProse(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	codeRoot := platformTestPath("Users", "operator", "code")
	docsRoot := filepath.Join(codeRoot, "kopos", "docs")
	content := "Pause that topic and count markdown files recursively in " + docsRoot + ". Report the count and the tool-backed method."
	resolution := ResolveInspectionTarget(
		content,
		workspace,
		[]string{codeRoot},
	)
	if resolution.ClarificationRequired {
		t.Fatal("explicit docs path should resolve without clarification")
	}
	want := docsRoot
	if len(resolution.ResolvedPaths) != 1 || resolution.ResolvedPaths[0] != want {
		t.Fatalf("resolved paths = %v, want %q", resolution.ResolvedPaths, want)
	}
	if strings.Contains(strings.ToLower(resolution.ResolvedPaths[0]), "report") {
		t.Fatalf("resolved path swallowed prose: %q", resolution.ResolvedPaths[0])
	}
}

func TestReferencesPriorInspectionRoot_SameDocsTree(t *testing.T) {
	if !looksLikeFocusedInspectionTurn("Still in the docs tree, identify architecture-related docs you see.") {
		t.Fatal("same docs-tree follow-up should be a focused inspection turn")
	}
	if !referencesPriorInspectionRoot("Still in the docs tree, identify architecture-related docs you see.") {
		t.Fatal("same docs-tree follow-up should reference prior inspection root")
	}
}

func TestLooksLikeFocusedInspectionTurn_ReturnToTopicUsesPriorToolFactsIsSynthesis(t *testing.T) {
	content := "Return to the original topic. What did we narrow the Kopos technical-debt discussion down to, what docs/filesystem tool-backed facts interrupted us, and how should those facts affect the recommendation?"
	if looksLikeFocusedInspectionTurn(content) {
		t.Fatal("return-to-topic synthesis over prior tool-backed facts should not become a fresh inspection turn")
	}
}

func TestResolveFilesystemDestination_DesktopVaultAlias(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	desktopVault := platformTestPath("Users", "operator", "Desktop", "My Vault")
	resolution := ResolveFilesystemDestination(
		"write the report as a new document to my obsidian vault on my desktop",
		workspace,
		[]string{
			desktopVault,
			platformTestPath("Users", "operator", "code"),
			filepath.Join(workspace, "Vault"),
		},
		filepath.Join(workspace, "Vault"),
	)
	if resolution.ClarificationRequired {
		t.Fatal("desktop vault destination should resolve without clarification")
	}
	if resolution.ResolvedRoot != desktopVault {
		t.Fatalf("resolved root = %q, want Desktop vault", resolution.ResolvedRoot)
	}
	if resolution.UseConfiguredVault {
		t.Fatal("desktop vault should not be treated as configured default vault")
	}
}

func TestResolveFilesystemDestination_ConfiguredVaultDefault(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	desktopVault := platformTestPath("Users", "operator", "Desktop", "My Vault")
	resolution := ResolveFilesystemDestination(
		"Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault",
		workspace,
		[]string{
			desktopVault,
			filepath.Join(workspace, "Vault"),
		},
		desktopVault,
	)
	if resolution.ClarificationRequired {
		t.Fatal("configured Obsidian vault destination should resolve without clarification")
	}
	if resolution.ResolvedRoot != desktopVault {
		t.Fatalf("resolved root = %q, want configured Desktop vault", resolution.ResolvedRoot)
	}
	if !resolution.UseConfiguredVault {
		t.Fatal("configured Obsidian vault destination should be marked as configured vault")
	}
}

func TestResolveFilesystemDestination_ExplicitConfiguredVaultPathWinsBeforeDesktopAlias(t *testing.T) {
	workspace := platformTestPath("Users", "operator", ".kopos", "workspace")
	desktopVault := platformTestPath("Users", "operator", "Desktop", "My Vault")
	resolution := ResolveFilesystemDestination(
		"Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at "+desktopVault,
		workspace,
		[]string{
			filepath.Join(workspace, "Vault"),
		},
		desktopVault,
	)
	if resolution.ClarificationRequired {
		t.Fatal("explicit configured vault path should resolve without clarification")
	}
	if resolution.ResolvedRoot != desktopVault {
		t.Fatalf("resolved root = %q, want configured Desktop vault", resolution.ResolvedRoot)
	}
	if !resolution.UseConfiguredVault {
		t.Fatal("explicit configured vault path should be marked as configured vault")
	}
}

func TestResolveSourceCodeTarget_CurrentRepoRoot(t *testing.T) {
	codeRoot := platformTestPath("Users", "operator", "code")
	currentRoot := filepath.Join(codeRoot, "kopos-v1.0.8-verifier")
	content := "Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events."
	if !looksLikeSourceBackedCodeTask(content) {
		t.Fatal("source-backed refactor prompt should be detected")
	}
	resolution := ResolveSourceCodeTarget(
		content,
		currentRoot,
		[]string{
			platformTestPath("Users", "operator", "Desktop", "My Vault"),
			codeRoot,
		},
	)
	if resolution.ResolvedRoot != currentRoot {
		t.Fatalf("resolved root = %q", resolution.ResolvedRoot)
	}
	if resolution.PromptSummary == "" {
		t.Fatal("source-backed code target should produce a prompt summary")
	}
}

// On loyd (2026-11-18) both mail prompts below were classified as filesystem
// inspections because "show me" and "content(s)" are inspection keywords. The
// turns lost the mail tools, and the inspection-listing recovery replaced a
// correct draft answer with "I observed ... in the inspected path." A prompt
// about mail must not get the filesystem envelope.
func TestLooksLikeFocusedInspectionTurn_MailPromptsAreNotFilesystemInspection(t *testing.T) {
	for _, prompt := range []string{
		"you have a draft email in gmail, please show me the contents so I can approve them for sending",
		"great, show me the content of that one draft",
		"list the messages in my inbox",
		"check my email for anything from the bank",
	} {
		if looksLikeFocusedInspectionTurn(prompt) {
			t.Errorf("mail prompt classified as filesystem inspection: %q", prompt)
		}
	}
}

// The mail exclusion must not hide real filesystem work. A prompt that names a
// path, or a filesystem object next to a weak mail word, is still an inspection.
func TestLooksLikeFocusedInspectionTurn_FilesystemPromptsWithMailWordsStayInspection(t *testing.T) {
	for _, prompt := range []string{
		"show me the contents of ~/Documents/drafts",
		"list the files in the drafts folder",
		"find the draft notes in my vault",
	} {
		if !looksLikeFocusedInspectionTurn(prompt) {
			t.Errorf("filesystem prompt lost its inspection classification: %q", prompt)
		}
	}
}
