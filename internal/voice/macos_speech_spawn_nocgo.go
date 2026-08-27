//go:build darwin && !cgo

package voice

import (
	"context"
	"fmt"
)

// runMacOSSpeechHelper needs the disclaim spawn (macos_speech_spawn_darwin.go), which is cgo:
// the private libSystem symbol it weak-imports is how the helper claims its own TCC
// responsibility. A darwin build with CGO_ENABLED=0 -- the CI cross-compile -- excludes that
// file, so without this stub the plain-Go darwin callers reference a symbol nothing defines.
// The feature genuinely cannot run without the disclaim spawn, so the stub fails loud with
// FailureUnavailable, the same classification the cgo path returns when the symbol is missing.
func runMacOSSpeechHelper(_ context.Context, _ string, _ []string, _ string) (stdout, stderr []byte, exitCode int, err error) {
	return nil, nil, 0, classify(FailureUnavailable, fmt.Errorf("the macOS Speech transcriber is unavailable in this build: it was compiled without cgo, so the disclaim spawn that keeps TCC responsibility with the helper cannot run"))
}
