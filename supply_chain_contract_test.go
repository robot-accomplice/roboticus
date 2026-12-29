package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The install script is piped into a shell by users, and the release workflow downloads binaries that
// it bundles. A redirect to plain HTTP, a moved action tag or a broad token on an unrelated job lets
// someone else change what a user runs (KOP-163). These tests hold each of those closed.

var (
	shellCall   = regexp.MustCompile(`(^|[\s(|$])(curl|wget)\s+[-$]`)
	actionUse   = regexp.MustCompile(`uses:\s*([^@\s]+)@(\S+)`)
	commitSHA   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	curlHTTPSet = `CURL_HTTPS="--proto =https --tlsv1.2"`

	piperRuntimeScript = "scripts/build-voice-runtime.sh"
	piperSourceScript  = "scripts/build-piper-darwin-arm64.sh"
)

// codeLines returns the lines of path that are not comments.
func codeLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return out
}

func TestSupplyChain_DownloadsRefusePlainHTTP(t *testing.T) {
	install, err := os.ReadFile("scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(install), curlHTTPSet) {
		t.Fatalf("scripts/install.sh does not define %s", curlHTTPSet)
	}
	for path, want := range map[string]map[string]string{
		"scripts/install.sh":            {"curl": "$CURL_HTTPS", "wget": "$WGET_HTTPS"},
		".github/workflows/release.yml": {"curl": "--proto '=https' --tlsv1.2"},
		piperRuntimeScript:              {"curl": "--proto '=https' --tlsv1.2"},
		piperSourceScript:               {"curl": "--proto '=https' --tlsv1.2"},
	} {
		for i, line := range codeLines(t, path) {
			m := shellCall.FindStringSubmatch(line)
			if m == nil || strings.Contains(line, m[2]+" --help") { // a probe downloads nothing
				continue
			}
			flag, ok := want[m[2]]
			if !ok {
				t.Errorf("%s: %s call has no HTTPS rule: %s", path, m[2], strings.TrimSpace(line))
				continue
			}
			if !strings.Contains(line, flag) {
				t.Errorf("%s:%d: %s call without %s: %s", path, i+1, m[2], flag, strings.TrimSpace(line))
			}
		}
	}
}

// A tag can be moved to other code. GitHub owns actions/*, so only third-party actions must name a
// commit.
func TestSupplyChain_ThirdPartyActionsPinnedToCommit(t *testing.T) {
	for _, path := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml", ".github/workflows/pack-release.yml"} {
		for _, line := range codeLines(t, path) {
			m := actionUse.FindStringSubmatch(line)
			if m == nil || strings.HasPrefix(m[1], "actions/") || strings.HasPrefix(m[1], "./") {
				continue
			}
			if !commitSHA.MatchString(m[2]) {
				t.Errorf("%s: %s is pinned to %q, not a commit SHA", path, m[1], m[2])
			}
		}
	}
}

// The Piper runtime bundles upstream binaries into the release. curl checks TLS, not content, so a changed
// upstream file would ship unless the build compares each archive to a pinned sha256 before it unpacks
// it. A tag bump with stale pins must fail the build, not ship unverified.
func TestSupplyChain_PiperDownloadsPinnedBeforeExtraction(t *testing.T) {
	// Both release jobs that build the runtime must run the pinned script, not an inline copy of it.
	runs := 0
	for _, line := range codeLines(t, ".github/workflows/release.yml") {
		if strings.Contains(line, "run: bash "+piperRuntimeScript) {
			runs++
		}
	}
	if runs < 2 {
		t.Fatalf("release.yml runs %s in %d jobs, want the ubuntu build job and the darwin/arm64 job", piperRuntimeScript, runs)
	}

	var step []string
	for _, line := range codeLines(t, piperRuntimeScript) {
		// Join shell continuations so a curl and its -o target are on one line.
		if n := len(step); n > 0 && strings.HasSuffix(strings.TrimSpace(step[n-1]), `\`) {
			step[n-1] = strings.TrimSuffix(strings.TrimSpace(step[n-1]), `\`) + " " + strings.TrimSpace(line)
			continue
		}
		step = append(step, line)
	}
	body := strings.Join(step, "\n")

	assets := []string{"piper-phonemize_macos_x64.tar.gz"}
	for _, m := range regexp.MustCompile(`PIPER_ASSET="([^"$]+)"`).FindAllStringSubmatch(body, -1) {
		assets = append(assets, m[1])
	}
	// darwin/arm64 downloads no upstream runtime: it is built from source (see below).
	if len(assets) < 5 {
		t.Fatalf("found %d Piper assets, want the 4 runtime archives and the phonemize archive: %v", len(assets), assets)
	}
	for _, name := range assets {
		pin := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(name) + `\)\s+echo\s+"[0-9a-f]{64}"`)
		if !pin.MatchString(body) {
			t.Errorf("Piper asset %s has no pinned sha256", name)
		}
	}

	target := regexp.MustCompile(`-o\s+("[^"]+")`)
	extracted := 0
	for i, line := range step {
		if !shellCall.MatchString(line) {
			continue
		}
		m := target.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("Piper curl without an -o target: %s", strings.TrimSpace(line))
			continue
		}
		verified := false
		for _, next := range step[i+1:] {
			if strings.Contains(next, "verify_piper_asset "+m[1]) {
				verified = true
			}
			if (strings.Contains(next, "unzip ") || strings.Contains(next, "tar x")) && strings.Contains(next, m[1]) {
				extracted++
				if !verified {
					t.Errorf("Piper download %s is unpacked before verify_piper_asset checks it", m[1])
				}
				break
			}
		}
	}
	// The runtime archive and the phonemize archive. Fewer means the scan matched nothing to check.
	if extracted < 2 {
		t.Errorf("checked %d unpacked Piper downloads, want at least 2", extracted)
	}
}

// Only the job that publishes the release writes to the repository. A write grant at workflow level
// gives it to every step of every job.
func TestSupplyChain_ReleaseWriteTokenOnlyInReleaseJob(t *testing.T) {
	topKey := regexp.MustCompile(`^([a-z_-]+):`)
	jobKey := regexp.MustCompile(`^  ([a-z_-]+):\s*$`)
	section, job := "", ""
	for _, line := range codeLines(t, ".github/workflows/release.yml") {
		if m := topKey.FindStringSubmatch(line); m != nil {
			section, job = m[1], ""
		} else if m := jobKey.FindStringSubmatch(line); m != nil && section == "jobs" {
			job = m[1]
		}
		if !strings.Contains(line, ": write") || job == "release" {
			continue
		}
		where := "section " + section
		if job != "" {
			where = "job " + job
		}
		t.Errorf("release.yml grants %q in %s", strings.TrimSpace(line), where)
	}
}

// The darwin/arm64 Piper runtime is built from source because the upstream arm64 asset holds an
// x86_64 binary. Each git source must be fetched by a full commit SHA (content-addressed), and the one
// release archive (onnxruntime) must be compared to its pinned sha256 before it is unpacked.
func TestSupplyChain_PiperSourceBuildPinned(t *testing.T) {
	body := strings.Join(codeLines(t, piperSourceScript), "\n")

	fetches := regexp.MustCompile(`(?m)^fetch_commit "\$\{([A-Z]+)_REPO\}" "\$\{([A-Z]+)_COMMIT\}"`).FindAllStringSubmatch(body, -1)
	if len(fetches) < 5 {
		t.Fatalf("found %d pinned source fetches, want espeak-ng, piper-phonemize, fmt, spdlog and piper", len(fetches))
	}
	for _, f := range fetches {
		if f[1] != f[2] {
			t.Errorf("fetch_commit pairs %s_REPO with %s_COMMIT", f[1], f[2])
		}
		pin := regexp.MustCompile(`(?m)^` + f[2] + `_COMMIT="[0-9a-f]{40}"`)
		if !pin.MatchString(body) {
			t.Errorf("%s_COMMIT is not a full commit SHA", f[2])
		}
	}
	if !strings.Contains(body, `"$(git -C "${dir}" rev-parse HEAD)"`) {
		t.Error("fetch_commit does not check the checked-out commit")
	}

	if !regexp.MustCompile(`(?m)^ORT_SHA256="[0-9a-f]{64}"`).MatchString(body) {
		t.Error("onnxruntime has no pinned sha256")
	}
	verify, extract := strings.Index(body, `!= "${ORT_SHA256}"`), strings.Index(body, `tar xzf "${WORK}/ort.tgz"`)
	if verify < 0 || extract < 0 || verify > extract {
		t.Error("onnxruntime is unpacked before its sha256 is checked")
	}
}
