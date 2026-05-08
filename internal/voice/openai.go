package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

const (
	openAITranscriptionPath = "/audio/transcriptions"
	openAISpeechPath        = "/audio/speech"
	openAIFileField         = "file"
	openAIModelField        = "model"
	openAIResponseFormat    = "response_format"
	openAIVerboseJSON       = "verbose_json"
	openAIVoiceField        = "voice"
	openAIInputField        = "input"
	headerAuthorization     = "Authorization"
	headerBearerPrefix      = "Bearer "
	headerContentType       = "Content-Type"
	contentTypeJSON         = "application/json"
)

type OpenAIAdapter struct {
	cfg    Config
	client *http.Client
}

func NewOpenAIAdapter(cfg Config) *OpenAIAdapter {
	cfg = DefaultConfig(cfg)
	return &OpenAIAdapter{
		cfg:    cfg,
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (a *OpenAIAdapter) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if len(req.Audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	start := time.Now()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filename := req.Filename
	if filename == "" {
		filename = "audio." + string(req.Format)
	}
	part, err := writer.CreateFormFile(openAIFileField, filename)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("voice transcribe form: %w", err))
	}
	if _, err := part.Write(req.Audio); err != nil {
		return nil, classify(FailureInvalidAudio, err)
	}
	_ = writer.WriteField(openAIModelField, a.cfg.STTModel)
	_ = writer.WriteField(openAIResponseFormat, openAIVerboseJSON)
	_ = writer.Close()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.APIBaseURL+openAITranscriptionPath, &body)
	if err != nil {
		return nil, classify(FailureBackendFailed, err)
	}
	httpReq.Header.Set(headerContentType, writer.FormDataContentType())
	if a.cfg.APIKey != "" {
		httpReq.Header.Set(headerAuthorization, headerBearerPrefix+a.cfg.APIKey)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("voice transcribe: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, classify(FailureBackendFailed, fmt.Errorf("voice transcribe %d: %s", resp.StatusCode, string(respBody)))
	}

	var raw struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("voice transcribe decode: %w", err))
	}
	return &TranscriptionResult{
		Text:          raw.Text,
		Language:      raw.Language,
		Duration:      raw.Duration,
		Confidence:    1.0,
		Backend:       BackendOpenAI,
		Model:         a.cfg.STTModel,
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}

func (a *OpenAIAdapter) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	start := time.Now()
	voiceName := req.Voice
	if voiceName == "" {
		voiceName = a.cfg.TTSVoice
	}
	payload := map[string]string{
		openAIModelField: a.cfg.TTSModel,
		openAIVoiceField: voiceName,
		openAIInputField: req.Text,
	}
	body, _ := json.Marshal(payload)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.APIBaseURL+openAISpeechPath, bytes.NewReader(body))
	if err != nil {
		return nil, classify(FailureBackendFailed, err)
	}
	httpReq.Header.Set(headerContentType, contentTypeJSON)
	if a.cfg.APIKey != "" {
		httpReq.Header.Set(headerAuthorization, headerBearerPrefix+a.cfg.APIKey)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("voice synthesize: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, classify(FailureBackendFailed, fmt.Errorf("voice synthesize %d: %s", resp.StatusCode, string(respBody)))
	}

	audio, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("voice synthesize read: %w", err))
	}
	return &SynthesisResult{
		Audio:         audio,
		Backend:       BackendOpenAI,
		Model:         a.cfg.TTSModel,
		Voice:         voiceName,
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}
