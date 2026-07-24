//go:build !darwin

package voice

import (
	"context"
	"fmt"
)

// runMacOSSpeechHelper is macOS-only: it wraps SFSpeechRecognizer through the
// roboticus-speech helper and the disclaim spawn that keeps TCC responsibility with
// the helper. On every other platform the backend cannot run, so this substitute
// fails loud with FailureUnsupported rather than pretending a transcript. The whole
// file compiles on non-darwin so the STT switch that references NewMacOSSpeechTranscriber
// still builds cross-platform.
func runMacOSSpeechHelper(_ context.Context, _ string, _ []string, _ string) (stdout, stderr []byte, exitCode int, err error) {
	return nil, nil, 0, classify(FailureUnsupported, fmt.Errorf("the macOS Speech transcriber requires macOS; it is unavailable on this platform"))
}
