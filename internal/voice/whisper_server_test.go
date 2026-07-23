package voice

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testWhisperServerModel      = "ggml-base.en"
	testWhisperServerOtherModel = "ggml-tiny.en"
	testWhisperServerTranscript = "hello from the sidecar"
	testWhisperServerLanguage   = "en"
	// testWhisperServerDigest / testWhisperServerOtherDigest stand in for the digest the
	// daemon measures off the provisioned model file: the value the transcriber's pin is
	// compared against, and the one a foreign listener cannot produce.
	testWhisperServerDigest      = "9f1a0c2b3d4e5f60718293a4b5c6d7e8f90112233445566778899aabbccddeeff"
	testWhisperServerOtherDigest = "00112233445566778899aabbccddeeff9f1a0c2b3d4e5f60718293a4b5c6d7e8"
)

// whisperServerStubInference overrides what POST /inference returns, letting a
// test drive the transcriber's response-handling paths (a failing status, or a
// body shaped like an empty transcript) instead of always the canned success
// payload. A zero value keeps the canned success behavior.
type whisperServerStubInference struct {
	status int    // HTTP status /inference responds with; 0 means 200
	body   string // raw response body /inference writes; empty means the canned success transcript
}

// newWhisperServerStub builds an httptest.Server that answers whisper-server's
// real endpoints: GET /health reports readiness plus (for our bundled sidecar)
// the attested model and artifact digest, and POST /inference returns a
// verbose_json transcript. reportedModel and reportedDigest are what /health
// attests, both empty being a STOCK whisper-server that attests nothing;
// inferenceCalled records whether the transcription endpoint was hit so a
// fail-closed test can prove it was not. inference optionally overrides the
// /inference response; omit it for the canned success payload.
func newWhisperServerStub(t *testing.T, reportedModel, reportedDigest string, inferenceCalled *bool, inference ...whisperServerStubInference) *httptest.Server {
	t.Helper()
	var override whisperServerStubInference
	if len(inference) > 0 {
		override = inference[0]
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == whisperServerHealthPath:
			w.Header().Set(headerContentType, contentTypeJSON)
			payload := map[string]string{"status": "ok"}
			if reportedModel != "" {
				payload["model"] = reportedModel
			}
			if reportedDigest != "" {
				payload["artifact_sha256"] = reportedDigest
			}
			_ = json.NewEncoder(w).Encode(payload)
		case r.Method == http.MethodPost && r.URL.Path == whisperServerInferencePath:
			if inferenceCalled != nil {
				*inferenceCalled = true
			}
			if override.status != 0 && override.status != http.StatusOK {
				http.Error(w, override.body, override.status)
				return
			}
			w.Header().Set(headerContentType, contentTypeJSON)
			if override.body != "" {
				_, _ = w.Write([]byte(override.body))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text":     testWhisperServerTranscript,
				"language": testWhisperServerLanguage,
				"duration": 1.5,
			})
		default:
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
}

func TestWhisperServerTranscriber_SuccessNamesConfiguredModel(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerModel, testWhisperServerDigest, &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:         []byte("fake-audio-bytes"),
		Format:        AudioWav,
		SourceChannel: DefaultSourceChannel,
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if !inferenceCalled {
		t.Fatalf("inference endpoint was never called")
	}
	if result.Text != testWhisperServerTranscript {
		t.Fatalf("text = %q, want %q", result.Text, testWhisperServerTranscript)
	}
	if result.Model != testWhisperServerModel {
		t.Fatalf("model = %q, want %q (every transcript names the model that produced it)", result.Model, testWhisperServerModel)
	}
	if result.Backend != BackendBundledWhisper {
		t.Fatalf("backend = %q, want %q", result.Backend, BackendBundledWhisper)
	}
	if result.Language != testWhisperServerLanguage {
		t.Fatalf("language = %q, want %q", result.Language, testWhisperServerLanguage)
	}
	if result.SourceChannel != DefaultSourceChannel {
		t.Fatalf("source channel = %q, want %q", result.SourceChannel, DefaultSourceChannel)
	}
}

// A stock whisper.cpp whisper-server attests nothing: /health is a bare status. It
// is also the realistic squatter on the transcriber-facing port, so treating a
// missing attestation as a pass is how audio reaches a process this daemon does not
// own and comes back labelled with the configured model. It must be a refusal, and
// the refusal must happen before any audio is sent.
func TestWhisperServerTranscriber_UnattestedEndpointGetsNoAudio(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, "", "", &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if result != nil {
		t.Fatalf("result = %#v, want nil: an endpoint that attests nothing is not the daemon-owned one", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
	if inferenceCalled {
		t.Fatal("audio was POSTed to a listener that attested nothing; the transcriber must refuse before sending")
	}
}

// The endpoint is alive and names the right model, but the artifact behind it is a
// different file than the caller pinned - a daemon serving a stale or swapped model.
// The digest is the control that catches it: the model NAME is the same string on
// both sides and cannot detect this, which is exactly why the comparison is on bytes.
func TestWhisperServerTranscriber_ArtifactDigestMismatchFailsClosed(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerModel, testWhisperServerOtherDigest, &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if result != nil {
		t.Fatalf("result = %#v, want nil on artifact mismatch", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
	msg := err.Error()
	if !strings.Contains(msg, testWhisperServerOtherDigest) || !strings.Contains(msg, testWhisperServerDigest) {
		t.Fatalf("error %q must name both the served and the pinned artifact digests", msg)
	}
	if inferenceCalled {
		t.Fatal("inference was called against an artifact the caller did not pin")
	}
}

// The floor-model failure: the running sidecar loaded a DIFFERENT model than the
// config pins. The transcriber must refuse to transcribe and name both models.
func TestWhisperServerTranscriber_ModelMismatchFailsClosed(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerOtherModel, testWhisperServerDigest, &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if result != nil {
		t.Fatalf("result = %#v, want nil on model mismatch", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
	msg := err.Error()
	if !strings.Contains(msg, testWhisperServerOtherModel) {
		t.Fatalf("error %q must name the loaded model %q", msg, testWhisperServerOtherModel)
	}
	if !strings.Contains(msg, testWhisperServerModel) {
		t.Fatalf("error %q must name the configured model %q", msg, testWhisperServerModel)
	}
	if inferenceCalled {
		t.Fatalf("inference endpoint was called despite model mismatch; must not transcribe against an unknown model")
	}
}

func TestWhisperServerTranscriber_UnreachableFailsLoud(t *testing.T) {
	server := newWhisperServerStub(t, testWhisperServerModel, testWhisperServerDigest, nil)
	baseURL := server.URL
	server.Close() // connection now refused

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: baseURL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: http.DefaultClient})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if result != nil {
		t.Fatalf("result = %#v, want nil when sidecar is unreachable", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want class %s", err, FailureUnavailable)
	}
}

func TestWhisperServerTranscriber_ServerErrorFailsLoud(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "model still loading", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if result != nil {
		t.Fatalf("result = %#v, want nil on server error", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
}

// Model verification passes (health reports the configured model), so
// inference is actually reached. The /inference endpoint then fails with a
// 500 whose body still parses as a valid transcript payload. The transcriber
// must classify this as a backend failure and return a nil result rather than
// decoding and returning that body as if it were a real transcript. Deleting
// the /inference non-2xx status check in postInference is the mutation that
// turns this test red: without it, the fabricated text below would surface as
// a successful TranscriptionResult instead of an error.
func TestWhisperServerTranscriber_InferenceServerErrorFailsLoud(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerModel, testWhisperServerDigest, &inferenceCalled, whisperServerStubInference{
		status: http.StatusInternalServerError,
		body:   `{"text":"fabricated-transcript-must-not-surface","language":"en","duration":2.5}`,
	})
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if !inferenceCalled {
		t.Fatalf("inference endpoint was never called; model verification should have passed")
	}
	if result != nil {
		t.Fatalf("result = %#v, want nil on inference server error (not a fabricated transcript)", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
}

// Model verification passes and inference returns 200 with a text field that
// is empty (whitespace-only), the anti-fabrication guard's core promise: an
// empty transcript is a failure, never a silently-empty success. Deleting the
// empty-transcript guard in postInference is the mutation that turns this
// test red: without it, the zero-value TranscriptionResult with an empty Text
// would be returned as a successful transcription.
func TestWhisperServerTranscriber_EmptyTranscriptFailsLoud(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerModel, testWhisperServerDigest, &inferenceCalled, whisperServerStubInference{
		body: `{"text":"  ","language":"en","duration":1.0}`,
	})
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: server.URL, ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: server.Client()})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if !inferenceCalled {
		t.Fatalf("inference endpoint was never called; model verification should have passed")
	}
	if result != nil {
		t.Fatalf("result = %#v, want nil on empty transcript (never fabricate a transcript)", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want class %s", err, FailureBackendFailed)
	}
	if !strings.Contains(err.Error(), "empty transcript") {
		t.Fatalf("error %q must name the empty-transcript guard", err.Error())
	}
}

func TestWhisperServerTranscriber_EmptyAudioRejected(t *testing.T) {
	transcriber := NewWhisperServerTranscriber(WhisperServerConfig{BaseURL: "http://127.0.0.1:0", ModelName: testWhisperServerModel, ArtifactSHA256: testWhisperServerDigest, Client: http.DefaultClient})
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{Format: AudioWav})
	if result != nil {
		t.Fatalf("result = %#v, want nil for empty audio", result)
	}
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureInvalidAudio {
		t.Fatalf("error = %#v, want class %s", err, FailureInvalidAudio)
	}
}

var _ Transcriber = (*WhisperServerTranscriber)(nil)
