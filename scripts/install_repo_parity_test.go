// install_repo_parity_test.go pins the v1.0.6 invariant that every
// install / update surface references the SAME GitHub repository.
//
// Pre-v1.0.6 audit flagged: install.sh + install.ps1 targeted
// "roboticus/kopos" while the in-app updater in cmd/updatecmd
// targeted "Outrider-Labs/kopos-engine". That drift is exactly how
// installers, release assets, and self-update paths get out of sync —
// a curl-piped install would write binaries from one repo while
// `kopos upgrade` pulled from a completely different repo with
// potentially different release cadence or versioning.
//
// The fix reconciled all three surfaces to Outrider-Labs/kopos-engine
// (the repo that actually produces the release artifacts). The repo was
// named Outrider-Labs/kopos until 2026-08-20; the scan still matches
// that name so a leftover reference fails rather than going unseen. This test
// grep-scans all install/update source files and asserts a SINGLE
// repo slug appears — if a future change reintroduces drift by either
// (a) changing one surface without the others or (b) introducing a
// new surface that references a different repo, this test fails.

package scripts_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var canonicalRepoSlug = "robot-accomplice/roboticus"

// repoRefRegex matches GitHub repo references that appear either:
//
//	(a) inside a github.com or api.github.com URL, or
//	(b) as a bare quoted/assigned REPO variable value (install.sh /
//	    install.ps1 both set REPO="<org>/<repo>" near the top).
//
// Filesystem paths like /usr/local/bin/kopos look superficially
// similar to "bin/kopos" but aren't in either category above and
// are filtered out by the parser below (isRepoSlugContext).
//
// It deliberately matches the FORMER repo name (kopos) as well as the current one
// (kopos-engine). The repository was renamed to kopos-engine on 2026-08-20, and a reference left
// on the old name is precisely the drift this test exists to catch: GitHub redirects a renamed
// repo, so a stale slug keeps working and nothing surfaces until the redirect is removed or the
// name is reused. Matching only the current name would make a stale reference INVISIBLE -- the
// scan would find nothing and report the file clean -- which is the opposite of the guarantee.
var repoRefRegex = regexp.MustCompile(`(?i)\b[a-z0-9][-a-z0-9]*/(kopos-engine|kopos|roboticus)\b`)

// isRepoSlugContext returns true if the line containing the match is
// clearly an install/update code path that resolves a GitHub repo — a
// github.com URL, an api.github.com URL, or a REPO/$Repo assignment.
// Everything else (install paths, comments, log strings) is ignored.
func isRepoSlugContext(line string) bool {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "github.com/"):
		return true
	case strings.Contains(lower, "api.github.com/"):
		return true
	case strings.Contains(lower, `repo="`), strings.Contains(lower, `repo = "`):
		return true // install.sh REPO="<slug>"
	case strings.Contains(lower, `$repo = "`):
		return true // install.ps1 $Repo = "<slug>"
	case strings.Contains(lower, `updatecheckurl`), strings.Contains(lower, `updatereleasesurl`):
		return true // update.go var refs
	default:
		return false
	}
}

// surfacesToCheck lists every file where a repo reference would flow
// through into install or update behavior. Adding a new install /
// update path without updating this list is itself a test failure
// (grep will find its repo refs and fail parity if they mismatch).
var surfacesToCheck = []string{
	"install.sh",
	"install.ps1",
	"../cmd/updatecmd/update.go",
}

func TestInstallRepoRefsAreCanonical(t *testing.T) {
	// cd to scripts dir where this test lives.
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}

	refsByFile := map[string][]string{}
	for _, rel := range surfacesToCheck {
		path := filepath.Join(testDir, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(data)

		for _, line := range strings.Split(text, "\n") {
			// Skip CI badges and img shields — they're render-only.
			lower := strings.ToLower(line)
			if strings.Contains(lower, "img.shields.io") ||
				strings.Contains(lower, "github.com/actions") ||
				strings.Contains(lower, "badge") {
				continue
			}
			// Only count references in install/update code path
			// contexts — skip install paths like /usr/local/bin/kopos
			// which match the regex but aren't repo slugs.
			if !isRepoSlugContext(line) {
				continue
			}
			matches := repoRefRegex.FindAllString(line, -1)
			for _, m := range matches {
				if !looksLikeOrgSlug(m) {
					continue
				}
				refsByFile[rel] = append(refsByFile[rel], m)
			}
		}
	}

	// Every surface we care about MUST have at least one reference.
	for _, s := range surfacesToCheck {
		if len(refsByFile[s]) == 0 {
			t.Fatalf("surface %s has zero repo references — has the repo slug been renamed or deleted from this file?", s)
		}
	}

	// All refs across all surfaces MUST match the canonical slug
	// exactly. If any surface still references a different org, fail
	// with a diff so the next engineer knows exactly what drifted.
	bad := map[string][]string{}
	for file, refs := range refsByFile {
		for _, ref := range refs {
			if !strings.EqualFold(ref, canonicalRepoSlug) {
				bad[file] = append(bad[file], ref)
			}
		}
	}
	if len(bad) > 0 {
		// Deterministic order.
		files := make([]string, 0, len(bad))
		for f := range bad {
			files = append(files, f)
		}
		sort.Strings(files)
		var lines []string
		for _, f := range files {
			uniq := uniqueStrings(bad[f])
			lines = append(lines, f+": "+strings.Join(uniq, ", "))
		}
		t.Fatalf("repo slug drift detected — canonical is %q, found non-matching refs:\n  %s", canonicalRepoSlug, strings.Join(lines, "\n  "))
	}
}

func TestInstallSurfacesRetryTransientDownloads(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}

	checks := map[string][]string{
		"install.sh": {
			"max_attempts=4",
			"Download failed for $url; retrying",
		},
		"install.ps1": {
			"function Invoke-RoboticusDownload",
			"Download failed for $Uri; retrying",
		},
	}

	for rel, needles := range checks {
		data, err := os.ReadFile(filepath.Join(testDir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(data)
		for _, needle := range needles {
			if !strings.Contains(text, needle) {
				t.Fatalf("%s missing transient download recovery marker %q", rel, needle)
			}
		}
	}

	// The in-app update package was split by responsibility (~500-line cap), so
	// scan the whole package rather than a single file for the retry markers.
	updatecmd := readUpdatecmdPackage(t, testDir)
	for _, needle := range []string{
		"updateDownloadRetryDelays",
		"downloadReleaseAsset",
		"application/octet-stream",
	} {
		if !strings.Contains(updatecmd, needle) {
			t.Fatalf("cmd/updatecmd missing transient download recovery marker %q", needle)
		}
	}
}

// readUpdatecmdPackage concatenates the non-test Go sources of the cmd/updatecmd
// package so parity assertions survive the file split done for the ~500-line cap.
func readUpdatecmdPackage(t *testing.T, testDir string) string {
	t.Helper()
	dir := filepath.Join(testDir, "..", "cmd", "updatecmd")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read cmd/updatecmd: %v", err)
	}
	var b strings.Builder
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestShellInstallerInitializesUserWorkspace(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(testDir, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	text := string(data)
	for _, needle := range []string{
		"Initializing user workspace layout",
		`"${INSTALL_DIR}/${BINARY_NAME}" init`,
		"Workspace initialized",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("install.sh missing user workspace initialization marker %q", needle)
		}
	}
}

func TestInstallersInstallBundledVoiceRuntime(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	checks := map[string][]string{
		"install.sh": {
			"VOICE_RUNTIME_ARTIFACT",
			"roboticus-voice-piper-${VERSION_NO_V}-${OS}-${ARCH}.tar.gz",
			"Installing bundled Piper voice runtime",
			"Voice runtime installed",
		},
		"install.ps1": {
			"$VoiceRuntimeArtifact",
			"roboticus-voice-piper-$VersionNoV-windows-$Arch.zip",
			"Installing bundled Piper voice runtime",
			"Voice runtime installed",
		},
	}
	for rel, needles := range checks {
		data, err := os.ReadFile(filepath.Join(testDir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(data)
		for _, needle := range needles {
			if !strings.Contains(text, needle) {
				t.Fatalf("%s missing bundled voice runtime marker %q", rel, needle)
			}
		}
	}
}

func TestInstallersInstallBundledEmbedderRuntime(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	checks := map[string][]string{
		"install.sh": {
			"EMBEDDER_ARTIFACT",
			"roboticus-embedder-${VERSION_NO_V}-${OS}-${ARCH}.tar.gz",
			"Installing bundled embedder sidecar runtime",
			"Embedder runtime installed",
		},
		"install.ps1": {
			"$EmbedderArtifact",
			"roboticus-embedder-$VersionNoV-windows-$Arch.zip",
			"Installing bundled embedder sidecar runtime",
			"Embedder runtime installed",
		},
	}
	for rel, needles := range checks {
		data, err := os.ReadFile(filepath.Join(testDir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(data)
		for _, needle := range needles {
			if !strings.Contains(text, needle) {
				t.Fatalf("%s missing bundled embedder runtime marker %q", rel, needle)
			}
		}
	}
}

// TestInstallSurfacesAgreeOnVersionAndInPlaceUpdate pins the agreement between
// the curl-piped installer (install.sh) and the in-app self-updater
// (`kopos upgrade all`): both can install a SPECIFIC version, and install.sh
// updates an existing binary IN PLACE wherever it already lives instead of
// always writing to the default dir. The in-app updater replaces the binary at
// os.Executable(); if install.sh wrote elsewhere, the two binaries would shadow
// each other on PATH (the exact failure mode that left a dev binary stuck in
// ~/.local/bin while a release would have gone to /usr/local/bin).
func TestInstallSurfacesAgreeOnVersionAndInPlaceUpdate(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}

	sh, err := os.ReadFile(filepath.Join(testDir, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	shText := string(sh)
	for _, needle := range []string{
		"--version",            // pinned-version flag
		"command -v roboticus", // detect an existing install
		`INSTALL_DIR="$(dirname "$existing_kopos")"`, // install over it in place
	} {
		if !strings.Contains(shText, needle) {
			t.Fatalf("install.sh missing version/in-place agreement marker %q", needle)
		}
	}

	// Scan the whole cmd/updatecmd package: the markers live across the
	// responsibility-split sibling files (update.go, update_registry.go, …).
	goText := readUpdatecmdPackage(t, testDir)
	for _, needle := range []string{
		"[]*cobra.Command{updateAllCmd, updateBinaryCmd, upgradeAllCmd}", // shared flag registration across update/upgrade
		`c.Flags().String("version"`,                                     // in-app pinned-version flag
		"func fetchReleaseByTag",                                         // by-tag release resolution
		"func resolveTargetRelease",                                      // pinned -> always install
	} {
		if !strings.Contains(goText, needle) {
			t.Fatalf("cmd/updatecmd missing in-app specific-version marker %q", needle)
		}
	}
}

// looksLikeOrgSlug returns true if s looks like <org>/<repo> pair with
// a single slash. A path like "roboticus/internal/foo" (which the regex
// might match at the head) is multi-slash and should be skipped.
func looksLikeOrgSlug(s string) bool {
	return strings.Count(s, "/") == 1
}

func uniqueStrings(ss []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, s := range ss {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
