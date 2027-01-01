package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The speech helper's name exists in three places that had nothing connecting them:
//
//	sidecars/speech/build.sh        writes the binary            (a shell string)
//	.github/workflows/release.yml   packages and names the asset (a YAML string)
//	core.SpeechHelperBinaryName     is what the runtime opens    (a Go constant)
//
// On 2026-08-20 the product rename (10d79a7c) moved the Go constant to "roboticus-speech" and
// left build.sh emitting "roboticus-speech". Every Go test stayed green, because they all
// read the constant and were therefore self-consistent; the builder was the one participant
// nothing checked. CI would have produced an archive named roboticus-speech-<ver>-darwin-<arch>
// containing bin/roboticus-speech, the installer would have unpacked it, and macOS voice
// transcription would have been silently dead in the release: the runtime opens a path that
// nothing ever wrote.
//
// This is the enumerate-the-class rule applied to a name rather than to a code path. A
// protection that lives in one language cannot see the participants written in another, and
// the shell script was outside every gate the repository had.
func TestSpeechHelperNameAgreesAcrossBuilderAndRuntime(t *testing.T) {
	t.Parallel()

	name := core.SpeechHelperBinaryName
	if name == "" {
		t.Fatal("core.SpeechHelperBinaryName is empty")
	}

	build, err := os.ReadFile("sidecars/speech/build.sh")
	if err != nil {
		t.Fatalf("read build.sh: %v", err)
	}
	script := string(build)

	// The load-bearing line: swiftc's -o argument. If this disagrees with the constant,
	// the helper is built under a name the runtime never opens.
	if !strings.Contains(script, `"$OUT/`+name+`"`) {
		t.Errorf("sidecars/speech/build.sh does not write $OUT/%s.\n\n"+
			"core.SpeechHelperBinaryName is %q, so that is the only filename the runtime will\n"+
			"open (core.SpeechHelperBinaryPath). A builder emitting any other name produces an\n"+
			"artifact that installs correctly and is never found.", name, name)
	}

	// Catch drift in the other direction too: a stale name left anywhere in the script,
	// including the codesign identifier and the embedded CFBundleName. Anything ending in
	// "-speech" must start with the constant.
	stale := regexp.MustCompile(`[A-Za-z0-9_.]+-speech`)
	for _, m := range stale.FindAllString(script, -1) {
		if !strings.HasPrefix(m, name) {
			t.Errorf("sidecars/speech/build.sh still references %q; the helper is %q", m, name)
		}
	}

	// The release job names the asset from the same word. A mismatch here does not break
	// the runtime, but it breaks the installer's asset lookup, which is the same defect one
	// layer out.
	release, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	if !strings.Contains(string(release), name+"-${BUILD_VERSION}-darwin-") {
		t.Errorf(".github/workflows/release.yml does not build a %s-<version>-darwin-<arch> asset.\n"+
			"The installer resolves the download by that prefix (cmd/updatecmd/update_runtime.go).", name)
	}
}
