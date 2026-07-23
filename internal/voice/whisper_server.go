package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"roboticus/internal/textutil"
)

// BackendWhisperServer labels transcripts produced by the whisper-server sidecar.
// It is distinct from BackendWhisperCPP (the one-shot whisper-cli backend): the
// sidecar is a long-running HTTP process, not a per-call subprocess, so a reader
// can tell which path produced a transcript.
const BackendWhisperServer = "whisper-server"

const (
	// whisperServerHealthPath is whisper-server's readiness endpoint. Stock
	// whisper.cpp answers it with {"status":"ok"}; the bundled sidecar additionally
	// names the loaded model there so the transcriber can verify it before use.
	whisperServerHealthPath = "/health"
	// whisperServerInferencePath is whisper-server's transcription endpoint.
	whisperServerInferencePath = "/inference"

	whisperServerFileField           = "file"
	whisperServerResponseFormatField = "response_format"
	whisperServerVerboseJSON         = "verbose_json"

	// whisperServerMaxErrBodyBytes caps how much of a failing HTTP response body is
	// folded into an error message, so a large error page cannot bloat a log line.
	whisperServerMaxErrBodyBytes = 512
)

// WhisperServerTranscriber transcribes audio by talking to a running whisper.cpp
// whisper-server sidecar over HTTP. It stays a voice.Transcriber; it is never a
// model provider.
//
// modelName is the config-pinned model every transcript is attributed to
// (WhisperSpec.ModelName). Before transcribing, the transcriber probes the
// sidecar and, if the sidecar reports which model it loaded, refuses to
// transcribe when that disagrees with modelName. This is the anti-ambiguity
// rule: config said one model, the endpoint served another, and only the
// endpoint tells the truth. See the model-verification note on Transcribe for
// what happens when a stock sidecar reports no model at all.
type WhisperServerTranscriber struct {
	baseURL   string
	modelName string
	client    *http.Client
}

// NewWhisperServerTranscriber wires a transcriber to the sidecar at baseURL,
// attributing every transcript to modelName and issuing HTTP calls through hc.
func NewWhisperServerTranscriber(baseURL, modelName string, hc *http.Client) *WhisperServerTranscriber {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &WhisperServerTranscriber{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		modelName: strings.TrimSpace(modelName),
		client:    hc,
	}
}

// Transcribe verifies the sidecar's loaded model, then POSTs the audio to it and
// returns the transcript labelled with the configured model.
//
// Model verification: whisper.cpp's stock whisper-server exposes no loaded-model
// name (no /models or /props endpoint; /inference does not echo it; /health
// returns only a status). So verification depends on the sidecar reporting its
// model via /health. When it does and the reported model differs from the
// configured one, this fails closed and names both models rather than
// transcribing against an unknown model. When a stock sidecar reports no model,
// the transcriber trusts the authoritative name it was launched with (the sidecar
// owner is responsible for launching whisper-server with the pinned model file)
// rather than silently dropping the output label.
func (w *WhisperServerTranscriber) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if w == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("whisper-server transcriber is nil"))
	}
	if len(req.Audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	start := time.Now()

	if err := w.verifyLoadedModel(ctx); err != nil {
		return nil, err
	}

	text, language, duration, err := w.postInference(ctx, req)
	if err != nil {
		return nil, err
	}
	return &TranscriptionResult{
		Text:          text,
		Language:      language,
		Duration:      duration,
		Confidence:    1.0,
		Backend:       BackendWhisperServer,
		Model:         w.modelName,
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}

// verifyLoadedModel probes the sidecar's health endpoint and fails closed if it
// reports a model other than the configured one. A sidecar that reports no model
// is trusted against the launched name (see Transcribe's doc comment).
func (w *WhisperServerTranscriber) verifyLoadedModel(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, w.baseURL+whisperServerHealthPath, nil)
	if err != nil {
		return classify(FailureBackendFailed, fmt.Errorf("whisper-server health request: %w", err))
	}
	resp, err := w.client.Do(httpReq)
	if err != nil {
		return classify(FailureUnavailable, fmt.Errorf("whisper-server health probe: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return classify(FailureBackendFailed, fmt.Errorf("whisper-server health %d: %s", resp.StatusCode, readErrBody(resp.Body)))
	}
	var health struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		return classify(FailureBackendFailed, fmt.Errorf("whisper-server health decode: %w", err))
	}
	got := strings.TrimSpace(health.Model)
	if got != "" && got != w.modelName {
		return classify(FailureBackendFailed, fmt.Errorf("whisper sidecar loaded %q, config pins %q; refusing to transcribe against an unknown model", got, w.modelName))
	}
	return nil
}

// postInference POSTs the audio to the sidecar and parses the verbose_json reply.
func (w *WhisperServerTranscriber) postInference(ctx context.Context, req TranscriptionRequest) (text, language string, duration float64, err error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filename := req.Filename
	if filename == "" {
		filename = "audio." + string(req.Format)
	}
	part, err := writer.CreateFormFile(whisperServerFileField, filename)
	if err != nil {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server transcribe form: %w", err))
	}
	if _, err := part.Write(req.Audio); err != nil {
		return "", "", 0, classify(FailureInvalidAudio, err)
	}
	_ = writer.WriteField(whisperServerResponseFormatField, whisperServerVerboseJSON)
	_ = writer.Close()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, w.baseURL+whisperServerInferencePath, &body)
	if err != nil {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server transcribe request: %w", err))
	}
	httpReq.Header.Set(headerContentType, writer.FormDataContentType())

	resp, err := w.client.Do(httpReq)
	if err != nil {
		return "", "", 0, classify(FailureUnavailable, fmt.Errorf("whisper-server transcribe: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server transcribe %d: %s", resp.StatusCode, readErrBody(resp.Body)))
	}
	var raw struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server transcribe decode: %w", err))
	}
	text = strings.TrimSpace(raw.Text)
	if text == "" {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server produced an empty transcript"))
	}
	return text, strings.TrimSpace(raw.Language), raw.Duration, nil
}

// readErrBody reads a failing response body and truncates it rune-safely so an
// error message stays bounded.
func readErrBody(r io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(r, whisperServerMaxErrBodyBytes+1))
	return textutil.TruncateBytes(strings.TrimSpace(string(raw)), whisperServerMaxErrBodyBytes)
}
