package scripts_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestReleaseWorkflowPreflightsSiteDispatchSecret(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"release_preflight:",
		"name: Release Preflight",
		"SITE_DISPATCH_PAT: ${{ secrets.SITE_DISPATCH_PAT }}",
		"Missing SITE_DISPATCH_PAT",
		"repos/Outrider-Labs/kopos-site",
		"--jq '.full_name' | grep -Fx 'Outrider-Labs/kopos-site'",
		"needs: [release_preflight]",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing preflight marker %q", marker)
		}
	}

	preflightIndex := strings.Index(workflow, "release_preflight:")
	publishIndex := strings.Index(workflow, "name: Publish Release")
	if preflightIndex < 0 || publishIndex < 0 {
		t.Fatalf("release workflow missing preflight or publish job")
	}
	if preflightIndex > publishIndex {
		t.Fatalf("release preflight must appear before publish job")
	}
}

func TestReleaseWorkflowReusesOnlyExactTreeMatchedCIEvidence(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	// Reuse must be keyed on the commit git-TREE, not the commit SHA: a
	// develop->main promotion merge commit (and a release-notes-only delta that
	// already rode develop CI) carries a new SHA but the same tree, so SHA-keyed
	// reuse re-ran the full race for no gain. The match itself goes through the
	// single tested decision script so the release path and the CI path cannot
	// drift apart.
	required := []string{
		"actions: read",
		"name: Check reusable CI evidence for exact release tree",
		"id: ci_reuse",
		`RESOLVED_SHA="$(git rev-list -n 1 "${TAG_NAME}")"`,
		`RESOLVED_TREE="$(git rev-parse "${RESOLVED_SHA}^{tree}")"`,
		"--workflow ci.yml",
		`.commit.tree.sha`,
		"scripts/ci-reuse-match.sh",
		`CI evidence lookup unavailable; release workflow will run full pre-release tests.`,
		"reuse_ci=true",
		"steps.ci_reuse.outputs.reuse_ci != 'true'",
		"name: Report reused CI evidence",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing exact-tree CI reuse marker %q", marker)
		}
	}

	// The old commit-SHA-keyed reuse must be gone: keying on the exact commit SHA
	// is precisely what defeated reuse across promotion merge commits.
	for _, forbidden := range []string{
		"name: Check reusable CI evidence for exact release SHA",
		`--commit "${RESOLVED_SHA}"`,
		".headSha == \\\"${RESOLVED_SHA}\\\"",
	} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("release workflow still carries stale commit-SHA reuse marker %q", forbidden)
		}
	}

	notesIndex := strings.Index(workflow, "name: Validate release notes and changelog")
	goSetupIndex := strings.Index(workflow, "name: Set up Go")
	if notesIndex < 0 || goSetupIndex < 0 {
		t.Fatalf("release workflow missing release notes validation or Go setup")
	}
	if notesIndex > goSetupIndex {
		t.Fatalf("release notes/changelog validation must run before optional duplicate test gates")
	}

	notesBlock := workflow[notesIndex:goSetupIndex]
	if strings.Contains(notesBlock, "steps.ci_reuse.outputs.reuse_ci") {
		t.Fatalf("release notes/changelog validation must not be skipped by reusable CI evidence")
	}
}

func TestReleaseWorkflowPublishesBundledPiperVoiceRuntime(t *testing.T) {
	workflow := piperReleaseSources(t)

	required := []string{
		"Build bundled Piper voice runtime",
		"PIPER_RELEASE_TAG=\"2023.11.14-2\"",
		"piper_macos_x64.tar.gz",
		"build-piper-darwin-arm64.sh", // darwin/arm64 is built from source: the upstream asset is x86_64
		"piper_windows_amd64.zip",
		"en_US-lessac-low.onnx",
		"kopos-voice-piper-${BUILD_VERSION}-${OS_NAME}-${ARCH_NAME}",
		"kopos-voice-piper-${TAG_NAME#v}-linux-amd64.tar.gz",
		"kopos-voice-piper-${TAG_NAME#v}-darwin-arm64.tar.gz",
		"kopos-voice-piper-${TAG_NAME#v}-windows-amd64.zip",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing bundled voice runtime marker %q", marker)
		}
	}
}

// TestReleaseWorkflowBundlesEmbedderRuntime pins the bundled embedder sidecar
// artifact: the release must repackage llama.cpp's CPU llama-server per platform
// into kopos-embedder-<ver>-<os>-<arch> so the updater/installer can fetch
// it. The llama.cpp build tag is pinned (a bump is a deliberate, tested change
// because it can shift the bundled embedder's vector output).
func TestReleaseWorkflowBundlesEmbedderRuntime(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"Build bundled embedder sidecar runtime",
		"LLAMA_TAG=\"b9632\"",
		"llama-${LLAMA_TAG}-bin-macos-arm64.tar.gz",
		"llama-${LLAMA_TAG}-bin-ubuntu-x64.tar.gz",
		"llama-${LLAMA_TAG}-bin-win-cpu-x64.zip",
		"kopos-embedder-${BUILD_VERSION}-${GOOS}-${GOARCH}",
		"llama-server", // the embedding server binary the artifact must contain
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing bundled embedder runtime marker %q", marker)
		}
	}
}

// TestReleaseWorkflowDoesNotBundleGPUBinary pins the operator directive (v1.3.9): NO
// platform-specific GPU llama-server binary is bundled. The package ships ONLY the CPU binary
// (runtime/bin, which is also the embedder and the no-GPU chat fallback); GPU binaries are pulled
// A LA CARTE at runtime for the host's detected silicon (vendor-native CUDA/ROCm/SYCL else Vulkan)
// by the daemon's async boot provisioner + `mechanic repair`. The Vulkan asset NAMES still appear
// in the llama_asset_sha256 pin table (that table is the shared pin source for the on-demand
// provisioner's drift test), so this guards the packaging STEP: no runtime/bin-gpu is populated
// and no VULKAN_ASSET is fetched into the bundle.
func TestReleaseWorkflowDoesNotBundleGPUBinary(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	forbidden := []string{
		"runtime/bin-gpu", // no bundled GPU binary dir
		"VULKAN_ASSET",    // no bundle-time Vulkan fetch
	}
	for _, marker := range forbidden {
		if strings.Contains(workflow, marker) {
			t.Fatalf("release workflow must NOT bundle a GPU binary, but found %q (GPU binaries are a-la-carte now)", marker)
		}
	}
}

// TestReleaseWorkflowVendorsMacOSPiperDylibs pins the macOS repair: upstream
// rhasspy/piper macOS tarballs ship the piper binary but omit the runtime
// dylibs (libespeak-ng/libpiper_phonemize/libonnxruntime), so the bundle must
// vendor them from rhasspy/piper-phonemize and expose them under the exact leaf
// names the binary's @rpath load commands request, or macOS piper aborts at
// launch with a dyld missing-library error.
func TestReleaseWorkflowVendorsMacOSPiperDylibs(t *testing.T) {
	workflow := piperReleaseSources(t)

	required := []string{
		"piper-phonemize",                  // the dylib source project
		"2023.11.14-4",                     // pinned piper-phonemize release
		"piper-phonemize_macos_x64.tar.gz", // x86_64 dylibs for the upstream darwin/amd64 binary
		"libucd",                           // the arm64 source build ships the lib libespeak-ng links
		"libespeak-ng.1.dylib",             // leaf-name symlink the binary requests
		"libpiper_phonemize.1.dylib",       // leaf-name symlink the binary requests
		".dSYM",                            // dSYM duplicate must be excluded when copying libonnxruntime.1.14.1.dylib
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing macOS Piper dylib-vendoring marker %q", marker)
		}
	}
}

// TestReleaseWorkflowVerifiesLlamaAssetChecksums pins the supply-chain contract:
// every fetched llama.cpp asset (CPU embedder + Vulkan chat-host binaries) must be
// SHA256-verified fail-closed against a pinned hash before it is extracted into the
// bundle. curl -fsSL only checks TLS, not content, so a corrupted/truncated/tampered
// download would otherwise ship silently. This test fails if the verify function, its
// fail-closed exits, or its post-fetch invocation is removed — the parallel of
// ProvisionGGUF's SHA256 gate on the GGUF. Hashes are pinned to LLAMA_TAG; a bump must
// refresh them (the missing-pin branch fails the build, not ships unverified).
func TestReleaseWorkflowVerifiesLlamaAssetChecksums(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"verify_llama_asset",                      // the fail-closed verifier
		"llama_asset_sha256",                      // the tag-pinned hash table
		"refusing to bundle an unverified binary", // missing-pin fail-closed branch
		"SHA256 mismatch for",                     // content-mismatch fail-closed branch
		`verify_llama_asset "${WORK_DIR}/${LLAMA_ASSET}" "${LLAMA_ASSET}"`, // CPU asset verified
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing llama-asset checksum-verification marker %q", marker)
		}
	}

	// Every asset the fetch case-statements can request must carry a non-empty pin,
	// or the build fails closed at release time. Guard it deterministically here.
	pinnedAssets := []string{
		"llama-${LLAMA_TAG}-bin-ubuntu-x64.tar.gz",
		"llama-${LLAMA_TAG}-bin-ubuntu-arm64.tar.gz",
		"llama-${LLAMA_TAG}-bin-macos-x64.tar.gz",
		"llama-${LLAMA_TAG}-bin-macos-arm64.tar.gz",
		"llama-${LLAMA_TAG}-bin-win-cpu-x64.zip",
		"llama-${LLAMA_TAG}-bin-ubuntu-vulkan-x64.tar.gz",
		"llama-${LLAMA_TAG}-bin-ubuntu-vulkan-arm64.tar.gz",
		"llama-${LLAMA_TAG}-bin-win-vulkan-x64.zip",
	}
	pinLine := regexp.MustCompile(`echo "[0-9a-f]{64}"`)
	for _, asset := range pinnedAssets {
		// The pin line is `<asset>) echo "<64-hex>" ;;` — assert the asset name and a
		// 64-char hex hash appear together.
		idx := strings.Index(workflow, asset+")")
		if idx == -1 {
			t.Fatalf("release workflow has no SHA256 pin entry for fetched asset %q", asset)
		}
		lineEnd := strings.IndexByte(workflow[idx:], '\n')
		if lineEnd == -1 {
			lineEnd = len(workflow) - idx
		}
		if line := workflow[idx : idx+lineEnd]; !pinLine.MatchString(line) {
			t.Fatalf("asset %q pin line lacks a 64-hex SHA256: %q", asset, line)
		}
	}
}

// The soak-evidence gate is an indelible part of release_preflight: the soak
// suite is local-only so CI cannot run it, but a release must not ship without
// the recorded evidence (scorecard embedded in the notes, audit refreshed for
// the version, ABORT premortem artifact present). This test makes silently
// deleting or detaching that step a build failure — the whole point of the gate
// is that "self-attested" cannot quietly come back (release-procedure
// preconditions 4, 10, 11).
func TestReleaseWorkflowEnforcesSoakEvidence(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"name: Validate release soak and premortem evidence",
		"=== Release soak suite scorecard ===",
		"-release-notes.md",
		"-abort.md",
		"docs/testing/soak-suite-audit.md",
		"Missing release soak evidence",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing soak-evidence marker %q", marker)
		}
	}

	// The step must live INSIDE release_preflight (before the next job), so no
	// job re-ordering can publish without it.
	preflightIndex := strings.Index(workflow, "release_preflight:")
	stepIndex := strings.Index(workflow, "name: Validate release soak and premortem evidence")
	nextJobIndex := strings.Index(workflow, "name: Pre-release Validation")
	if preflightIndex < 0 || stepIndex < 0 || nextJobIndex < 0 {
		t.Fatalf("release workflow missing preflight job, soak-evidence step, or validation job")
	}
	if preflightIndex >= stepIndex || stepIndex >= nextJobIndex {
		t.Fatalf("soak-evidence step must be inside release_preflight (preflight=%d, step=%d, nextJob=%d)",
			preflightIndex, stepIndex, nextJobIndex)
	}
}

// A release-defining blocker recorded in Release Truth must not be shippable-past
// by ceremony: the preflight refuses the tag while any blocker on the version
// being released is open. This test pins that step inside release_preflight so
// removing it (or detaching it from the job) is a build failure.
func TestReleaseWorkflowRefusesOpenReleaseTruthBlockers(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	workflowPath := filepath.Join(testDir, "..", ".github", "workflows", "release.yml")
	raw, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	required := []string{
		"name: Refuse to release past an open Release Truth blocker",
		"docs/architext/data/releases/",
		"Open Release Truth blocker",
		"Missing Release Truth",
	}
	for _, marker := range required {
		if !strings.Contains(workflow, marker) {
			t.Fatalf("release workflow missing Release Truth blocker marker %q", marker)
		}
	}

	preflightIndex := strings.Index(workflow, "release_preflight:")
	stepIndex := strings.Index(workflow, "name: Refuse to release past an open Release Truth blocker")
	nextJobIndex := strings.Index(workflow, "name: Pre-release Validation")
	if preflightIndex < 0 || stepIndex < 0 || nextJobIndex < 0 {
		t.Fatalf("release workflow missing preflight job, blocker step, or validation job")
	}
	if preflightIndex >= stepIndex || stepIndex >= nextJobIndex {
		t.Fatalf("Release Truth blocker step must be inside release_preflight (preflight=%d, step=%d, nextJob=%d)",
			preflightIndex, stepIndex, nextJobIndex)
	}
}

// piperReleaseSources returns the release workflow together with the scripts its Piper steps run,
// because the Piper runtime build moved out of the workflow into those scripts.
func piperReleaseSources(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	for _, rel := range []string{"../.github/workflows/release.yml", "build-voice-runtime.sh", "build-piper-darwin-arm64.sh"} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		all.Write(raw)
		all.WriteString("\n")
	}
	return all.String()
}

// Decision D (docs/decisions/2026-12-09-memory-search.md) chose DuckDB (C10) for the vector leg,
// which requires CGO_ENABLED=1. Pin the release workflow so released binaries do not silently
// fall back to the slower CGO_ENABLED=0 row-store vector scan.
func TestReleaseWorkflowBuildsWithCGOForDuckDB(t *testing.T) {
	raw, err := os.ReadFile("../.github/workflows/release.yml")
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	yml := string(raw)
	for _, needle := range []string{
		`runs-on: ${{ matrix.runner }}`,
		`CGO_ENABLED: "1"`,
		`aarch64-linux-gnu-gcc`,
		`x86_64-w64-mingw32-gcc`,
		`runner: macos-latest`,
		`shasum -a 256`,
	} {
		if !strings.Contains(yml, needle) {
			t.Errorf("release.yml missing required CGO DuckDB release build contract %q", needle)
		}
	}
	if strings.Contains(yml, `CGO_ENABLED: "0"`) {
		t.Error("release.yml must not disable CGO in release builds (Decision D requires DuckDB vector store)")
	}
}
