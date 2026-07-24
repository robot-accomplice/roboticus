package voice

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeMacOSSpeechFake writes a POSIX helper script standing in for roboticus-speech.
// It is invoked exactly as the transcriber invokes the real helper
// (transcribe --locale <bcp47> <audiofile>) and prints canned output so the Go
// backend's parsing, on-device enforcement, and failure classification can be
// exercised without the OS recognizer or a TCC grant.
func writeMacOSSpeechFake(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	return writeExecutable(t, filepath.Join(dir, "roboticus-speech-fake"), body)
}

func TestMacOSSpeechTranscribe_SuccessHonestAttribution(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
printf '%s\n' '{"text":"hello from on-device","engine":"macos-speech","recognizer":"SFSpeechRecognizer","on_device":true,"locale":"en-US"}'
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("wav bytes"),
		Format: AudioWav,
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if result.Text != "hello from on-device" {
		t.Fatalf("text = %q, want the helper transcript", result.Text)
	}
	// Backend is the honest friendly name; it must never imply a bundled speech model.
	if result.Backend != BackendMacOSSpeech {
		t.Fatalf("backend = %q, want %q", result.Backend, BackendMacOSSpeech)
	}
	// Requirement 9: the attribution names Apple's on-device recognizer and the locale
	// truthfully, not a fabricated Roboticus model id.
	for _, want := range []string{"SFSpeechRecognizer", "on-device", "en-US"} {
		if !strings.Contains(result.Model, want) {
			t.Fatalf("model attribution %q does not name %q", result.Model, want)
		}
	}
	if strings.Contains(strings.ToLower(result.Model), "roboticus") {
		t.Fatalf("model attribution %q must not imply a Roboticus model", result.Model)
	}
	if result.Language != "en-US" {
		t.Fatalf("language = %q, want the recognized locale", result.Language)
	}
}

func TestMacOSSpeechTranscribe_RejectsNonOnDevice(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	// A response claiming success but NOT confirming on-device recognition must be
	// refused: accepting it would silently endorse Apple's server recognition, the
	// exact silent-cloud-fallback the transparency guarantee forbids.
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
printf '%s\n' '{"text":"leaked to the cloud","engine":"macos-speech","recognizer":"SFSpeechRecognizer","on_device":false,"locale":"en-US"}'
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("wav bytes"), Format: AudioWav})
	if err == nil {
		t.Fatalf("expected refusal, got transcript %q", result.Text)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want classified %s", err, FailureBackendFailed)
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "on-device") || !strings.Contains(msg, "server") {
		t.Fatalf("refusal %q must name that it would not accept off-device / server recognition", err.Error())
	}
}

func TestMacOSSpeechTranscribe_NotAuthorizedClassified(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	// The last stderr line is the error JSON per the helper contract; the transcriber
	// must map not_authorized to an actionable FailureUnavailable.
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
echo "some diagnostic noise" 1>&2
printf '%s\n' '{"error":"speech recognition is not authorized","reason":"not_authorized"}' 1>&2
exit 1
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	_, err = transcriber.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("wav bytes"), Format: AudioWav})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want classified %s", err, FailureUnavailable)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not authorized") {
		t.Fatalf("error %q should carry the helper's not-authorized reason", err.Error())
	}
}

func TestMacOSSpeechTranscribe_GarbageOutputClassified(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	// Exit 0 but unparseable stdout must never become a fabricated transcript.
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
printf '%s\n' 'this is not json at all'
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("wav bytes"), Format: AudioWav})
	if err == nil {
		t.Fatalf("expected classified failure, got transcript %q", result.Text)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want classified %s", err, FailureBackendFailed)
	}
}

func TestMacOSSpeechTranscribe_DeadlineExceeded(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the macOS Speech transcriber shells out through the darwin disclaim-spawn path")
	}
	// The helper carries no self-timeout, so a stalled recognition must be bounded by
	// the transcriber. A helper that outlives the deadline must yield a classified
	// error promptly rather than hanging the caller for the full sleep.
	fake := writeMacOSSpeechFake(t, `#!/bin/sh
sleep 30
`)
	transcriber, err := NewMacOSSpeechTranscriber(MacOSSpeechConfig{ExecutablePath: fake})
	if err != nil {
		t.Fatalf("NewMacOSSpeechTranscriber: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = transcriber.Transcribe(ctx, TranscriptionRequest{Audio: []byte("wav bytes"), Format: AudioWav})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a deadline error, got success")
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want classified %s", err, FailureBackendFailed)
	}
	// The 30s sleep proves the deadline fired rather than the process running to completion.
	if elapsed > 10*time.Second {
		t.Fatalf("Transcribe took %s; the deadline was not enforced", elapsed)
	}
}

func TestResolveMacOSSpeechExecutable_RejectsMissingConfiguredPath(t *testing.T) {
	_, err := ResolveMacOSSpeechExecutable("/definitely/not/roboticus-speech")
	if err == nil {
		t.Fatal("expected missing configured path to fail")
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want classified %s", err, FailureUnavailable)
	}
}

// TestMacOSSpeechOnDeviceRefusal_RefusesOffDevice is the LoudFallback contract witness, run on
// every platform (the refusal is pure). A helper result not confirming on_device must be refused
// with a classified error that names it would not accept off-device / server recognition; an
// on-device result passes. Dropping the enforcement reddens this test.
func TestMacOSSpeechOnDeviceRefusal_RefusesOffDevice(t *testing.T) {
	if err := macOSSpeechOnDeviceRefusal(macOSSpeechResult{OnDevice: true}); err != nil {
		t.Fatalf("an on-device result must pass, got %v", err)
	}
	err := macOSSpeechOnDeviceRefusal(macOSSpeechResult{OnDevice: false})
	if err == nil {
		t.Fatal("an off-device result must be refused, not accepted")
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want classified %s", err, FailureBackendFailed)
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "on-device") || !strings.Contains(msg, "server") {
		t.Fatalf("refusal %q must name that it would not accept off-device / server recognition", err.Error())
	}
}

// TestMacOSSpeechAttribution_NamesRecognizerAndLocale is the OutputNamesEngineAndModel contract
// witness, run on every platform (attribution is pure). The model field must name Apple's on-device
// recognizer and the locale truthfully and must never imply a Roboticus model id. Pointing the
// attribution at a fabricated model reddens this test.
func TestMacOSSpeechAttribution_NamesRecognizerAndLocale(t *testing.T) {
	got := macOSSpeechAttribution(macOSSpeechResult{Recognizer: "SFSpeechRecognizer"}, "fr-FR")
	for _, want := range []string{"Apple", "SFSpeechRecognizer", "on-device", "fr-FR"} {
		if !strings.Contains(got, want) {
			t.Fatalf("attribution %q does not name %q", got, want)
		}
	}
	if strings.Contains(strings.ToLower(got), "roboticus") {
		t.Fatalf("attribution %q must not imply a Roboticus model", got)
	}
}
