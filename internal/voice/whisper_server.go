package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"time"

	"roboticus/internal/textutil"
)

// BackendBundledWhisper is THE declaration of the bundled whisper sidecar's friendly process
// name, and the only place the string is written (enforced by TestBundledSidecarContract,
// requirement 1). It labels every transcript and every readiness problem the sidecar produces.
//
// The name is `bundled-whisper.cpp` rather than `whisper-server` because the `bundled-` prefix
// is the whole point: it says this process came WITH roboticus, names the engine it runs, and
// says it is NOT the operator's own install of that engine. The previous label named only the
// upstream binary, so a transcript from this daemon-owned sidecar and a transcript from an
// operator's own whisper-server read identically - and provenance that has to be inferred is
// exactly what requirement 9 forbids. BackendWhisperCPP (the operator's exec-per-call
// whisper-cli) stays a separate label for the same reason.
const BackendBundledWhisper = "bundled-whisper.cpp"

const (
	// whisperServerHealthPath is whisper-server's readiness endpoint. Stock
	// whisper.cpp answers it with {"status":"ok"} and nothing else; the
	// daemon-owned endpoint additionally attests the launched model and the digest
	// measured off its file, which is what the transcriber verifies before use.
	whisperServerHealthPath = "/health"
	// whisperServerInferencePath is whisper-server's transcription endpoint.
	whisperServerInferencePath = "/inference"

	// whisperServerDefaultUploadBase names the multipart part when the source channel
	// supplied no filename of its own.
	whisperServerDefaultUploadBase = "audio"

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
// (WhisperSpec.ModelName); artifactSHA256 is that spec's pinned content hash.
// Before sending any audio the transcriber requires the endpoint to ATTEST both
// (see verifyAttestation). Nothing about knowing the endpoint's address confers
// trust on whoever answers there, so an endpoint that does not attest gets no
// audio at all.
type WhisperServerTranscriber struct {
	baseURL        string
	modelName      string
	artifactSHA256 string
	ffmpegPath     string
	client         *http.Client
}

// WhisperServerConfig is what the sidecar transcriber is built from, shaped like
// WhisperCPPConfig because the two transcribers front the SAME engine and must be
// configured from the same operator settings. FFmpegPath is the reason it is a struct
// rather than a widening parameter list: the sidecar path normalizes audio through the
// identical resolver the exec-per-call path uses, so voice.ffmpeg_path has to reach it.
type WhisperServerConfig struct {
	BaseURL        string
	ModelName      string
	ArtifactSHA256 string
	FFmpegPath     string
	Client         *http.Client
}

// NewWhisperServerTranscriber wires a transcriber to the sidecar at cfg.BaseURL,
// requiring it to attest cfg.ArtifactSHA256, attributing every transcript to
// cfg.ModelName and issuing HTTP calls through cfg.Client.
func NewWhisperServerTranscriber(cfg WhisperServerConfig) *WhisperServerTranscriber {
	hc := cfg.Client
	if hc == nil {
		hc = http.DefaultClient
	}
	return &WhisperServerTranscriber{
		baseURL:        strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		modelName:      strings.TrimSpace(cfg.ModelName),
		artifactSHA256: strings.ToLower(strings.TrimSpace(cfg.ArtifactSHA256)),
		ffmpegPath:     strings.TrimSpace(cfg.FFmpegPath),
		client:         hc,
	}
}

// Transcribe requires the endpoint to attest the pinned artifact, then POSTs the
// audio to it and returns the transcript labelled with the configured model.
//
// Why an attestation and not a probe: whisper.cpp's stock whisper-server exposes
// no loaded-model name (no /models or /props endpoint; /inference does not echo
// it; /health returns only a status). The roboticus daemon therefore fronts it
// with an endpoint that reports the model it launched and the SHA256 it measured
// off that model file. An endpoint that cannot produce that attestation is not
// the daemon-owned one - it is a stock whisper-server, another instance, or an
// unrelated listener that happens to hold the port - and it gets no audio.
//
// What this establishes: the endpoint is live, and the artifact behind it is the
// one this caller pinned. What it does NOT establish is what whisper-server
// internally loaded; no endpoint it exposes can answer that, so the chain of
// custody ends at the measured file plus the launch argv.
func (w *WhisperServerTranscriber) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if w == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("whisper-server transcriber is nil"))
	}
	if len(req.Audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	start := time.Now()

	if err := w.verifyAttestation(ctx); err != nil {
		return nil, err
	}

	// whisper-server decodes exactly what the whisper.cpp CLI decodes, so the audio it
	// is handed goes through the SAME preparation the exec-per-call path runs: channel
	// voice notes arrive as ogg/opus (internal/mediaingress/prepare.go), and posting
	// that container verbatim is not a degraded transcription but a failed one. The
	// normalized format is carried forward so the uploaded filename names the bytes that
	// are actually sent, not the source container.
	audio, uploadFormat, err := normalizeWhisperAudio(ctx, w.ffmpegPath, req.Audio, req.Format)
	if err != nil {
		return nil, err
	}

	text, language, duration, err := w.postInference(ctx, req, audio, uploadFormat)
	if err != nil {
		return nil, err
	}
	return &TranscriptionResult{
		Text:          text,
		Language:      language,
		Duration:      duration,
		Confidence:    1.0,
		Backend:       BackendBundledWhisper,
		Model:         w.modelName,
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}

// verifyAttestation fails closed unless the endpoint attests the pinned artifact.
// It is the transcriber's use of probeWhisperAttestation: the probe decides, this
// turns the verdict into a classified voice error.
func (w *WhisperServerTranscriber) verifyAttestation(ctx context.Context) error {
	if class, err := probeWhisperAttestation(ctx, w.client, w.baseURL, w.modelName, w.artifactSHA256); err != nil {
		return classify(class, err)
	}
	return nil
}

// probeWhisperAttestation asks the endpoint at baseURL what it is serving and reports
// why that is not the pinned artifact, or nil when it is: the measured SHA256 must
// equal the configured pin, and the named model must equal the configured model. A
// missing attestation is a refusal, never a pass - that is the whole difference
// between this and trusting whoever holds the port (see Transcribe's doc comment).
//
// It is shared rather than copied because two callers must reach the SAME verdict:
// the transcriber decides whether to send audio, and readiness decides whether to
// tell the operator this box can transcribe. A second copy is how readiness comes to
// report a green box the transcriber then refuses to use, which is the class of
// defect the bundled-sidecar contract exists to end. The returned failure class is
// the transcriber's (FailureUnavailable for an endpoint that did not answer,
// FailureBackendFailed for one that answered wrongly); readiness ignores it and
// reports the error text.
func probeWhisperAttestation(ctx context.Context, client *http.Client, baseURL, modelName, artifactSHA256 string) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	wantDigest := strings.ToLower(strings.TrimSpace(artifactSHA256))
	wantModel := strings.TrimSpace(modelName)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+whisperServerHealthPath, nil)
	if err != nil {
		return FailureBackendFailed, fmt.Errorf("whisper-server health request: %w", err)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return FailureUnavailable, fmt.Errorf("whisper-server health probe: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FailureBackendFailed, fmt.Errorf("whisper-server health %d at %s: %s", resp.StatusCode, base, readErrBody(resp.Body))
	}
	var health struct {
		Model          string `json:"model"`
		ArtifactSHA256 string `json:"artifact_sha256"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		return FailureBackendFailed, fmt.Errorf("whisper-server health decode: %w", err)
	}
	gotDigest := strings.ToLower(strings.TrimSpace(health.ArtifactSHA256))
	if gotDigest == "" {
		return FailureBackendFailed, fmt.Errorf(
			"the listener at %s attests no artifact, so it is not the roboticus-owned whisper endpoint; refusing to send audio to it",
			base)
	}
	if gotDigest != wantDigest {
		return FailureBackendFailed, fmt.Errorf(
			"whisper sidecar serves artifact %s, config pins %s; refusing to transcribe against a different model file", gotDigest, wantDigest)
	}
	if got := strings.TrimSpace(health.Model); got != wantModel {
		return FailureBackendFailed, fmt.Errorf("whisper sidecar loaded %q, config pins %q; refusing to transcribe against an unknown model", got, wantModel)
	}
	return "", nil
}

// postInference POSTs the prepared audio to the sidecar and parses the verbose_json
// reply. audio and format are the NORMALIZED payload, never req.Audio/req.Format: the
// upload's filename extension is what whisper-server uses to pick a decoder, so naming
// transcoded PCM16 ".ogg" would undo the normalization at the last step.
func (w *WhisperServerTranscriber) postInference(ctx context.Context, req TranscriptionRequest, audio []byte, format AudioFormat) (text, language string, duration float64, err error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile(whisperServerFileField, uploadFilename(req.Filename, format))
	if err != nil {
		return "", "", 0, classify(FailureBackendFailed, fmt.Errorf("whisper-server transcribe form: %w", err))
	}
	if _, err := part.Write(audio); err != nil {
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

// uploadFilename names the multipart part after the bytes being uploaded. The channel's
// own filename is kept for provenance in whisper-server's logs, but its extension is
// replaced by the format actually being sent, so a transcoded voice.ogg uploads as
// voice.wav rather than lying about its container.
func uploadFilename(sourceName string, format AudioFormat) string {
	ext := strings.TrimPrefix(string(format), ".")
	if ext == "" {
		ext = string(AudioWav)
	}
	base := strings.TrimSpace(sourceName)
	if base == "" {
		base = whisperServerDefaultUploadBase
	} else {
		base = strings.TrimSuffix(base, path.Ext(base))
	}
	return base + "." + ext
}

// readErrBody reads a failing response body and truncates it rune-safely so an
// error message stays bounded.
func readErrBody(r io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(r, whisperServerMaxErrBodyBytes+1))
	return textutil.TruncateBytes(strings.TrimSpace(string(raw)), whisperServerMaxErrBodyBytes)
}
