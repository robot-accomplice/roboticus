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
)

// newWhisperServerStub builds an httptest.Server that answers whisper-server's
// real endpoints: GET /health reports readiness plus (for our bundled sidecar)
// the loaded model, and POST /inference returns a verbose_json transcript.
// reportedModel is what /health names as loaded; inferenceCalled records whether
// the transcription endpoint was hit so a fail-closed test can prove it was not.
func newWhisperServerStub(t *testing.T, reportedModel string, inferenceCalled *bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == whisperServerHealthPath:
			w.Header().Set(headerContentType, contentTypeJSON)
			payload := map[string]string{"status": "ok"}
			if reportedModel != "" {
				payload["model"] = reportedModel
			}
			_ = json.NewEncoder(w).Encode(payload)
		case r.Method == http.MethodPost && r.URL.Path == whisperServerInferencePath:
			if inferenceCalled != nil {
				*inferenceCalled = true
			}
			w.Header().Set(headerContentType, contentTypeJSON)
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
	server := newWhisperServerStub(t, testWhisperServerModel, &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(server.URL, testWhisperServerModel, server.Client())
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
	if result.Backend != BackendWhisperServer {
		t.Fatalf("backend = %q, want %q", result.Backend, BackendWhisperServer)
	}
	if result.Language != testWhisperServerLanguage {
		t.Fatalf("language = %q, want %q", result.Language, testWhisperServerLanguage)
	}
	if result.SourceChannel != DefaultSourceChannel {
		t.Fatalf("source channel = %q, want %q", result.SourceChannel, DefaultSourceChannel)
	}
}

// A stock whisper.cpp whisper-server does not report its loaded model, so the
// probe returns no model name. The transcriber then trusts the authoritative
// name it was launched with (its documented fallback) rather than skipping the
// output label: the transcript is still attributed to the configured model.
func TestWhisperServerTranscriber_TrustsLaunchedNameWhenServerReportsNoModel(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, "", &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(server.URL, testWhisperServerModel, server.Client())
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:  []byte("fake-audio-bytes"),
		Format: AudioWav,
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if !inferenceCalled {
		t.Fatalf("inference endpoint was never called")
	}
	if result.Model != testWhisperServerModel {
		t.Fatalf("model = %q, want %q", result.Model, testWhisperServerModel)
	}
}

// The floor-model failure: the running sidecar loaded a DIFFERENT model than the
// config pins. The transcriber must refuse to transcribe and name both models.
func TestWhisperServerTranscriber_ModelMismatchFailsClosed(t *testing.T) {
	inferenceCalled := false
	server := newWhisperServerStub(t, testWhisperServerOtherModel, &inferenceCalled)
	defer server.Close()

	transcriber := NewWhisperServerTranscriber(server.URL, testWhisperServerModel, server.Client())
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
	server := newWhisperServerStub(t, testWhisperServerModel, nil)
	baseURL := server.URL
	server.Close() // connection now refused

	transcriber := NewWhisperServerTranscriber(baseURL, testWhisperServerModel, http.DefaultClient)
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

	transcriber := NewWhisperServerTranscriber(server.URL, testWhisperServerModel, server.Client())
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

func TestWhisperServerTranscriber_EmptyAudioRejected(t *testing.T) {
	transcriber := NewWhisperServerTranscriber("http://127.0.0.1:0", testWhisperServerModel, http.DefaultClient)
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
