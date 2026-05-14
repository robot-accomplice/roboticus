package voice

import (
	"errors"
	"testing"
)

func TestNormalizeBackend_PiperAliases(t *testing.T) {
	for _, raw := range []string{BackendPiper, BackendAliasPiperTTS} {
		if got := NormalizeBackend(raw); got != BackendPiper {
			t.Fatalf("NormalizeBackend(%q) = %q, want %q", raw, got, BackendPiper)
		}
	}
}

func TestPiperSynthesizerRequiresModelPath(t *testing.T) {
	_, err := NewPiperSynthesizer(PiperConfig{ExecutablePath: "/bin/echo"})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want %s", err, FailureUnavailable)
	}
}

func TestBuildPiperSynthesisArgsIncludesModelOutputAndSpeaker(t *testing.T) {
	args := buildPiperSynthesisArgs("/models/en.onnx", "/tmp/out.wav", "2")
	want := []string{"--model", "/models/en.onnx", "--output_file", "/tmp/out.wav", "--speaker", "2"}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q; args=%#v", i, args[i], want[i], args)
		}
	}
}

func TestBuildPiperSynthesisArgsIgnoresNeutralDefaultVoice(t *testing.T) {
	args := buildPiperSynthesisArgs("/models/en.onnx", "/tmp/out.wav", DefaultTTSVoice)
	want := []string{"--model", "/models/en.onnx", "--output_file", "/tmp/out.wav"}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q; args=%#v", i, args[i], want[i], args)
		}
	}
}
