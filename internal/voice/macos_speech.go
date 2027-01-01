package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

const (
	// macOSSpeechBinary is the first-party helper wrapping the macOS on-device recognizer.
	// It is a HELPER over the OS engine, not a bundled speech model, which is why the
	// friendly backend name (BackendMacOSSpeech) does not read as bundled-speech.cpp. It is
	// the same name core declares for the installed layout, so the CI-built asset, the
	// installer's placement, and this resolver cannot drift on it.
	macOSSpeechBinary        = core.SpeechHelperBinaryName
	macOSSpeechSubcommand    = "transcribe"
	macOSSpeechLocaleFlag    = "--locale"
	macOSSpeechDefaultLocale = "en-US"

	macOSSpeechInputPrefix = "input"
	macOSSpeechStdoutFile  = "helper.stdout"
	macOSSpeechStderrFile  = "helper.stderr"

	// macOSSpeechTranscribeTimeout bounds a single transcription. The helper has no
	// self-timeout, so an on-device recognition that stalls must not hang the caller
	// forever. This ceiling is derived down from any earlier caller deadline (see
	// Transcribe), never up, so a caller-supplied shorter deadline still wins.
	macOSSpeechTranscribeTimeout = 5 * time.Minute

	// macOSSpeechStderrMax caps how much helper stderr is folded into a classified
	// error, so a misbehaving helper cannot flood the log through the error path.
	macOSSpeechStderrMax = 4096

	// The reasons the helper reports on the last stderr line when it exits non-zero.
	macOSSpeechReasonNotAuthorized       = "not_authorized"
	macOSSpeechReasonOnDeviceUnavailable = "on_device_unavailable"
	macOSSpeechReasonUnsupportedLocale   = "unsupported_locale"
)

type MacOSSpeechConfig struct {
	// ExecutablePath overrides discovery of the roboticus-speech helper. Empty means
	// resolve it on PATH, mirroring how MacOSSayConfig resolves say.
	ExecutablePath string
	// Locale is the BCP-47 tag handed to the recognizer; empty means the default.
	Locale string
	// FFmpegPath is the operator-configured ffmpeg used to normalize channel audio
	// (ogg/opus voice notes) before the helper reads the file. Empty means resolve
	// ffmpeg through the shared resolver.
	FFmpegPath string
}

type MacOSSpeechTranscriber struct {
	executablePath string
	locale         string
	ffmpegPath     string
}

var _ Transcriber = (*MacOSSpeechTranscriber)(nil)

func NewMacOSSpeechTranscriber(cfg MacOSSpeechConfig) (*MacOSSpeechTranscriber, error) {
	exe, err := ResolveMacOSSpeechExecutable(cfg.ExecutablePath)
	if err != nil {
		return nil, err
	}
	locale := strings.TrimSpace(cfg.Locale)
	if locale == "" {
		locale = macOSSpeechDefaultLocale
	}
	return &MacOSSpeechTranscriber{
		executablePath: exe,
		locale:         locale,
		ffmpegPath:     strings.TrimSpace(cfg.FFmpegPath),
	}, nil
}

// ResolveMacOSSpeechExecutable mirrors ResolveMacOSSayExecutable: an explicit path is
// checked for existence, otherwise the helper is discovered. Discovery prefers the bundled
// install location the upgrade writes to (<ConfigDir>/speech/bin/roboticus-speech) and falls
// back to PATH, so a helper installed by `roboticus upgrade` is found without the operator
// putting it on PATH, and an operator who did put it on PATH still works. A configured path
// that does not exist is an actionable FailureUnavailable rather than a silent miss.
func ResolveMacOSSpeechExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured macOS Speech helper %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	bundled := core.SpeechHelperBinaryPath(core.ConfigDir())
	if _, err := os.Stat(bundled); err == nil {
		return bundled, nil
	}
	path, err := exec.LookPath(macOSSpeechBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("macOS Speech helper %q not found at the bundled install path %q or on PATH", macOSSpeechBinary, bundled))
	}
	return path, nil
}

// macOSSpeechResult is the success JSON the helper prints on stdout.
type macOSSpeechResult struct {
	Text       string `json:"text"`
	Engine     string `json:"engine"`
	Recognizer string `json:"recognizer"`
	OnDevice   bool   `json:"on_device"`
	Locale     string `json:"locale"`
}

// macOSSpeechError is the failure JSON the helper prints on its last stderr line.
type macOSSpeechError struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

func (t *MacOSSpeechTranscriber) Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error) {
	if t == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("macOS Speech transcriber is nil"))
	}
	if len(req.Audio) == 0 {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("audio input is empty"))
	}
	start := time.Now()

	// Reuse the one whisper audio-preparation rule rather than writing a second
	// transcoder: SFSpeechURLRecognitionRequest reads wav/aiff/pcm directly (passed
	// through untouched), and the ogg/opus containers Telegram, Signal and WhatsApp
	// deliver are transcoded to 16 kHz mono wav through the shared ffmpeg resolver.
	// One rule for "what can the recognizer be handed" keeps the mac and whisper paths
	// from disagreeing and refuses an unsupported container before any file is written.
	audio, format, err := normalizeWhisperAudio(ctx, t.ffmpegPath, req.Audio, req.Format)
	if err != nil {
		return nil, err
	}

	dir, err := core.NewCaptureTempDir("macos-speech")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create macOS Speech temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	ext := strings.TrimPrefix(string(format), ".")
	if ext == "" {
		ext = string(AudioWav)
	}
	audioPath := filepath.Join(dir, macOSSpeechInputPrefix+"."+ext)
	if err := os.WriteFile(audioPath, audio, 0o600); err != nil {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("write macOS Speech audio input: %w", err))
	}

	// Impose a bounded deadline even when the caller passed a context with none. An
	// earlier caller deadline is preserved because WithTimeout only tightens.
	ctx, cancel := context.WithTimeout(ctx, macOSSpeechTranscribeTimeout)
	defer cancel()

	args := []string{macOSSpeechSubcommand, macOSSpeechLocaleFlag, t.locale, audioPath}
	stdout, stderr, exitCode, err := runMacOSSpeechHelper(ctx, t.executablePath, args, dir) //nolint:staticcheck // SA4023 reports at the CALL as well as the comparison; same reason as the line below, the non-darwin stub always errors and this call is unreachable off darwin
	if err != nil {                                                                         //nolint:staticcheck // the non-darwin runMacOSSpeechHelper stub always returns an error, so this is provably always true off darwin, where a macOS speech transcriber cannot run at all
		return nil, err
	}
	if exitCode != 0 {
		return nil, classifyMacOSSpeechFailure(stderr)
	}

	var res macOSSpeechResult
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(string(stdout))), &res); jsonErr != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("decode macOS Speech helper output: %w: %s", jsonErr, textutil.TruncateBytes(strings.TrimSpace(string(stdout)), macOSSpeechStderrMax)))
	}
	if strings.TrimSpace(res.Text) == "" {
		return nil, classify(FailureBackendFailed, fmt.Errorf("macOS Speech helper produced an empty transcript"))
	}
	// Defense in depth for the on-device transparency guarantee: the helper enforces
	// requiresOnDeviceRecognition, but the Go side must not trust a success response
	// that fails to confirm it. A transcript not confirmed on-device may have been
	// recognized by Apple's servers, so it is refused rather than accepted.
	if err := macOSSpeechOnDeviceRefusal(res); err != nil {
		return nil, err
	}

	locale := strings.TrimSpace(res.Locale)
	if locale == "" {
		locale = t.locale
	}
	return &TranscriptionResult{
		Text:          strings.TrimSpace(res.Text),
		Language:      locale,
		Confidence:    1.0,
		Backend:       BackendMacOSSpeech,
		Model:         macOSSpeechAttribution(res, locale),
		Latency:       time.Since(start),
		Format:        req.Format,
		SourceChannel: req.SourceChannel,
	}, nil
}

// macOSSpeechOnDeviceRefusal enforces the on-device transparency guarantee: a helper result that
// does not confirm on_device is refused as a classified error, so a transcript that may have been
// recognized by Apple's servers is never accepted. It is a pure function so the refusal is provable
// headlessly (the Transcribe path that reaches it needs macOS and the disclaim spawn), and it is
// the LoudFallback contract witness: dropping the refusal reddens TestMacOSSpeechOnDeviceRefusal.
func macOSSpeechOnDeviceRefusal(res macOSSpeechResult) error {
	if res.OnDevice {
		return nil
	}
	return classify(FailureBackendFailed, fmt.Errorf("refused macOS Speech transcript: the helper did not confirm on-device recognition, so the audio may have been sent to Apple's server recognition; off-device transcripts are not accepted"))
}

// macOSSpeechAttribution names what actually recognized the audio: Apple's on-device
// recognizer for the recognized locale. It is the requirement-9 "output names engine
// and model" rule told truthfully, so the model field never implies a Roboticus model.
func macOSSpeechAttribution(res macOSSpeechResult, locale string) string {
	recognizer := strings.TrimSpace(res.Recognizer)
	if recognizer == "" {
		recognizer = "on-device Speech"
	}
	return fmt.Sprintf("Apple %s on-device recognition (%s)", recognizer, locale)
}

// classifyMacOSSpeechFailure maps the helper's non-zero exit to a classified error. The
// contract puts the error JSON on the LAST stderr line, so earlier diagnostic noise is
// skipped. An unparseable stderr is still a classified backend failure carrying the raw
// tail, never a fabricated transcript.
func classifyMacOSSpeechFailure(stderr []byte) error {
	tail := lastNonEmptyLine(string(stderr))
	var helperErr macOSSpeechError
	if tail == "" || json.Unmarshal([]byte(tail), &helperErr) != nil || strings.TrimSpace(helperErr.Reason) == "" {
		return classify(FailureBackendFailed, fmt.Errorf("macOS Speech helper failed: %s", textutil.TruncateBytes(strings.TrimSpace(string(stderr)), macOSSpeechStderrMax)))
	}
	message := strings.TrimSpace(helperErr.Error)
	if message == "" {
		message = helperErr.Reason
	}
	switch helperErr.Reason {
	case macOSSpeechReasonNotAuthorized:
		return classify(FailureUnavailable, fmt.Errorf("macOS Speech Recognition is not authorized: %s; grant it in System Settings > Privacy & Security > Speech Recognition", message))
	case macOSSpeechReasonOnDeviceUnavailable:
		return classify(FailureUnavailable, fmt.Errorf("macOS on-device recognition is unavailable for the requested locale: %s", message))
	case macOSSpeechReasonUnsupportedLocale:
		return classify(FailureUnsupported, fmt.Errorf("macOS Speech does not support the requested locale: %s", message))
	default:
		return classify(FailureBackendFailed, fmt.Errorf("macOS Speech helper failed (%s): %s", helperErr.Reason, message))
	}
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return strings.TrimSpace(lines[i])
		}
	}
	return ""
}
