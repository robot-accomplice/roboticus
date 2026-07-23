package voice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The live consumer of the sidecar transcriber is internal/mediaingress/prepare.go,
// which hands it whatever a channel delivered. Telegram, Signal and WhatsApp voice
// notes are ogg/opus, and whisper.cpp cannot decode them: the exec-per-call path has
// always transcoded to 16 kHz mono PCM16 first, and rejected formats it has no
// transcode for. These tests exist because the sidecar path posted req.Audio VERBATIM,
// so enabling the sidecar silently removed BOTH behaviors - the transcode and the
// rejection - and every other test in this package passes Format: AudioWav, so nothing
// could see it.

// newWhisperInferenceCapture answers the attestation and records the exact bytes and
// filename uploaded to /inference, which is what "was the audio normalized before it
// left this process?" has to be judged against.
func newWhisperInferenceCapture(t *testing.T, uploaded *[]byte, uploadedName *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == whisperServerHealthPath:
			w.Header().Set(headerContentType, contentTypeJSON)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status":          "ok",
				"model":           testWhisperServerModel,
				"artifact_sha256": testWhisperServerDigest,
			})
		case r.Method == http.MethodPost && r.URL.Path == whisperServerInferencePath:
			_, params, err := mime.ParseMediaType(r.Header.Get(headerContentType))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			part, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			raw, err := io.ReadAll(part)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			*uploaded = raw
			*uploadedName = part.FileName()
			w.Header().Set(headerContentType, contentTypeJSON)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text":     testWhisperServerTranscript,
				"language": testWhisperServerLanguage,
			})
		default:
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
}

// TestWhisperServerTranscriber_NormalizesCompressedAudioBeforeUpload proves the
// sidecar path runs the SAME transcode the exec-per-call path runs: an ogg/opus voice
// note must reach whisper-server as normalized PCM16 wav, never as the raw container
// whisper.cpp cannot decode. The stub ffmpeg writes a marker so the assertion is on the
// bytes that actually left the process, not on whether ffmpeg was merely invoked.
func TestWhisperServerTranscriber_NormalizesCompressedAudioBeforeUpload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses POSIX helper scripts")
	}
	const normalizedMarker = "normalized-pcm16-wav"
	dir := t.TempDir()
	ffmpegArgsPath := filepath.Join(dir, "ffmpeg.args")
	ffmpegPath := writeExecutable(t, filepath.Join(dir, "ffmpeg"), `#!/bin/sh
printf '%s\n' "$@" > "`+ffmpegArgsPath+`"
for arg do out="$arg"; done
printf '`+normalizedMarker+`' > "$out"
`)

	var uploaded []byte
	var uploadedName string
	server := newWhisperInferenceCapture(t, &uploaded, &uploadedName)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{
		BaseURL:        server.URL,
		ModelName:      testWhisperServerModel,
		ArtifactSHA256: testWhisperServerDigest,
		FFmpegPath:     ffmpegPath,
		Client:         server.Client(),
	})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:         []byte("raw ogg opus container bytes"),
		Format:        AudioOgg,
		SourceChannel: "telegram",
		Filename:      "voice.ogg",
		ContentType:   "audio/ogg",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if result.Text != testWhisperServerTranscript {
		t.Fatalf("text = %q, want %q", result.Text, testWhisperServerTranscript)
	}
	if string(uploaded) != normalizedMarker {
		t.Fatalf("uploaded bytes = %q, want the ffmpeg-normalized %q (the raw ogg container must never reach whisper-server)",
			string(uploaded), normalizedMarker)
	}
	if !strings.HasSuffix(uploadedName, "."+string(AudioWav)) {
		t.Fatalf("uploaded filename = %q, want a .wav name matching the normalized bytes", uploadedName)
	}
	args, err := os.ReadFile(ffmpegArgsPath)
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	for _, want := range []string{"-ar\n" + ffmpegAudioSampleRate, "-ac\n" + ffmpegAudioChannels, "-c:a\n" + ffmpegPCM16Codec} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("ffmpeg args %q missing %q; the sidecar must request the same 16 kHz mono PCM16 the exec path does", string(args), want)
		}
	}
}

// TestWhisperServerTranscriber_RejectsUnsupportedFormat proves the sidecar path keeps
// the exec path's OTHER half: a container with no transcode rule is refused as
// FailureUnsupported before any audio is sent, rather than posted verbatim for
// whisper-server to fail on (or worse, silently mis-decode).
func TestWhisperServerTranscriber_RejectsUnsupportedFormat(t *testing.T) {
	var uploaded []byte
	var uploadedName string
	server := newWhisperInferenceCapture(t, &uploaded, &uploadedName)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{
		BaseURL:        server.URL,
		ModelName:      testWhisperServerModel,
		ArtifactSHA256: testWhisperServerDigest,
		Client:         server.Client(),
	})
	_, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:         []byte("some flac bytes"),
		Format:        AudioFormat("flac"),
		SourceChannel: "signal",
	})
	if err == nil {
		t.Fatal("Transcribe of an unsupported format returned no error; it must refuse rather than upload a container whisper.cpp cannot decode")
	}
	var failure *Error
	if !errors.As(err, &failure) || failure.Class != FailureUnsupported {
		t.Fatalf("Transcribe error = %v, want a %s failure", err, FailureUnsupported)
	}
	if uploaded != nil {
		t.Fatalf("unsupported audio was uploaded anyway (%d bytes)", len(uploaded))
	}
}
