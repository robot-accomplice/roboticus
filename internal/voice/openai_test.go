package voice

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

const (
	testOpenAIAPIKey     = "voice-test-key"
	testOpenAITTSModel   = "tts-test-model"
	testOpenAITTSVoice   = "voice-test"
	testOpenAITTSText    = "Roboticus voice output"
	testOpenAITTSAudio   = "fake-audio"
	testOpenAITTSFailure = `{"error":"tts failed"}`
)

func TestOpenAIAdapter_SynthesizePostsSpeechRequestAndReturnsAudio(t *testing.T) {
	var observedPath string
	var observedAuth string
	var observedContentType string
	var observedPayload map[string]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observedPath = r.URL.Path
		observedAuth = r.Header.Get(headerAuthorization)
		observedContentType = r.Header.Get(headerContentType)
		if err := json.NewDecoder(r.Body).Decode(&observedPayload); err != nil {
			t.Fatalf("decode synthesis request: %v", err)
		}
		w.Header().Set(headerContentType, "audio/mpeg")
		_, _ = w.Write([]byte(testOpenAITTSAudio))
	}))
	defer server.Close()

	adapter := NewOpenAIAdapter(Config{
		Enabled:    true,
		TTSModel:   testOpenAITTSModel,
		TTSVoice:   testOpenAITTSVoice,
		APIKey:     testOpenAIAPIKey,
		APIBaseURL: server.URL,
	})
	result, err := adapter.Synthesize(context.Background(), SynthesisRequest{
		Text:          testOpenAITTSText,
		Format:        AudioMP3,
		SourceChannel: DefaultSourceChannel,
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if observedPath != openAISpeechPath {
		t.Fatalf("path = %q, want %q", observedPath, openAISpeechPath)
	}
	if observedAuth != headerBearerPrefix+testOpenAIAPIKey {
		t.Fatalf("authorization = %q", observedAuth)
	}
	if observedContentType != contentTypeJSON {
		t.Fatalf("content type = %q, want %q", observedContentType, contentTypeJSON)
	}
	if observedPayload[openAIModelField] != testOpenAITTSModel {
		t.Fatalf("model payload = %q", observedPayload[openAIModelField])
	}
	if observedPayload[openAIVoiceField] != testOpenAITTSVoice {
		t.Fatalf("voice payload = %q", observedPayload[openAIVoiceField])
	}
	if observedPayload[openAIInputField] != testOpenAITTSText {
		t.Fatalf("input payload = %q", observedPayload[openAIInputField])
	}
	if string(result.Audio) != testOpenAITTSAudio {
		t.Fatalf("audio = %q", string(result.Audio))
	}
	if result.Backend != BackendOpenAI {
		t.Fatalf("backend = %q, want %q", result.Backend, BackendOpenAI)
	}
	if result.Model != testOpenAITTSModel {
		t.Fatalf("model = %q, want %q", result.Model, testOpenAITTSModel)
	}
	if result.Voice != testOpenAITTSVoice {
		t.Fatalf("voice = %q, want %q", result.Voice, testOpenAITTSVoice)
	}
	if result.Format != AudioMP3 {
		t.Fatalf("format = %q, want %q", result.Format, AudioMP3)
	}
	if result.SourceChannel != DefaultSourceChannel {
		t.Fatalf("source channel = %q, want %q", result.SourceChannel, DefaultSourceChannel)
	}
	if result.Latency <= 0 {
		t.Fatalf("latency = %s, want positive", result.Latency)
	}
}

func TestOpenAIAdapter_SynthesizeClassifiesBackendFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, testOpenAITTSFailure, http.StatusBadGateway)
	}))
	defer server.Close()

	adapter := NewOpenAIAdapter(Config{APIBaseURL: server.URL})
	_, err := adapter.Synthesize(context.Background(), SynthesisRequest{Text: testOpenAITTSText})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureBackendFailed {
		t.Fatalf("error = %#v, want %s", err, FailureBackendFailed)
	}
}
