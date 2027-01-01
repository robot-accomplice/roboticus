package voice

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

type AudioFormat string

const (
	AudioWav  AudioFormat = "wav"
	AudioOpus AudioFormat = "opus"
	AudioMP3  AudioFormat = "mp3"
	AudioOgg  AudioFormat = "ogg"
	AudioPCM  AudioFormat = "pcm"
	AudioAIFF AudioFormat = "aiff"
	AudioWebM AudioFormat = "webm"
)

const (
	BackendOpenAI     = "openai"
	BackendWhisperCPP = "whisper.cpp"
	BackendPiper      = "piper"
	BackendMacOSSay   = "macos_say"
	// BackendMacOSSpeech is the honest friendly name for the first-party helper over
	// Apple's on-device recognizer. It names a helper-over-the-OS-engine, NOT a bundled
	// speech model: there is no bundled-speech.cpp, because no speech engine or model is
	// shipped. The recognizer and locale model are the operating system's. It aliases
	// core.MacOSSpeechBackendName rather than restating the literal, so the bundled-sidecar
	// contract's one-name rule holds: the string is declared exactly once (in core).
	BackendMacOSSpeech = core.MacOSSpeechBackendName
	BackendAliasCloud  = "cloud"

	FailureDisabled      = "disabled"
	FailureUnsupported   = "unsupported"
	FailureUnavailable   = "unavailable"
	FailureInvalidAudio  = "invalid_audio"
	FailureLowConfidence = "low_confidence"
	FailureBackendFailed = "backend_failed"

	DefaultSTTModel       = core.DefaultVoiceSTTModel
	DefaultTTSModel       = core.DefaultVoiceTTSModel
	DefaultTTSVoice       = core.DefaultVoiceTTSVoice
	DefaultAPIBaseURL     = core.DefaultVoiceAPIBaseURL
	DefaultVoiceInputName = "voice-input"
	DefaultSampleRate     = core.DefaultVoiceSampleRate
	DefaultSourceChannel  = llm.SourceVoice
	AudioMediaTypePrefix  = "audio/"
	CurrentTurnStorageRef = llm.EphemeralVoiceStoragePrefix + "current-turn"

	BackendAliasWhisperCPPBare  = "whispercpp"
	BackendAliasWhisperCPPDash  = "whisper-cpp"
	BackendAliasLocal           = "local"
	BackendAliasLocalWhisper    = "local_whisper"
	BackendAliasPiperTTS        = "piper_tts"
	BackendAliasDarwinSay       = "darwin_say"
	BackendAliasSay             = "say"
	BackendAliasMacOSSpeechDash = "macos-speech"
	BackendAliasDarwinSpeech    = "darwin_speech"
)

type Config struct {
	Enabled bool

	STTBackend string
	TTSBackend string
	STTModel   string
	// STTLocale is the BCP-47 recognizer locale the macOS Speech helper is invoked with
	// (--locale). Only the macos_speech backend reads it; empty means the helper default.
	STTLocale string
	TTSModel  string
	TTSVoice  string
	TTSPath   string

	WhisperPath      string
	WhisperModelPath string

	// WhisperSidecarEnable selects the roboticus-managed whisper.cpp sidecar as THE
	// transcriber: a daemon-owned long-running process instead of an exec-per-call
	// whisper.cpp binary the operator installed. WhisperSidecarBaseURL is the
	// daemon-owned endpoint it is reached at, and WhisperSidecarSpec is the pinned
	// artifact the transcriber requires that endpoint to attest before sending audio.
	// The whole spec is carried rather than a copy of two of its fields: the model
	// name labels transcripts, the SHA256 is the integrity comparison, and the file
	// name is where readiness looks for the provisioned artifact.
	WhisperSidecarEnable  bool
	WhisperSidecarBaseURL string
	WhisperSidecarSpec    WhisperSpec

	FFmpegPath     string
	InputDeviceID  string
	OutputDeviceID string
	RuntimeDir     string

	SampleRate      int
	MinConfidence   float64
	StreamSentences bool
	StreamMinChars  int
	SpeechStyle     string
	APIKey          string
	APIBaseURL      string
}

func ConfigFromCore(cfg core.Config) Config {
	out := Config{
		Enabled:          cfg.Voice.Enabled,
		STTBackend:       cfg.Voice.STTBackend,
		TTSBackend:       cfg.Voice.TTSBackend,
		STTModel:         cfg.Voice.STTModel,
		STTLocale:        cfg.Voice.STTLocale,
		TTSModel:         cfg.Voice.TTSModel,
		TTSVoice:         cfg.Voice.TTSVoice,
		TTSPath:          cfg.Voice.TTSPath,
		WhisperPath:      cfg.Voice.WhisperPath,
		WhisperModelPath: cfg.Voice.WhisperModelPath,
		// The base URL is derived from the shared port helper the daemon binds, so the
		// two sides cannot disagree about where the sidecar lives. Knowing the address
		// confers no trust on whoever answers there: this mapping runs in processes with
		// no daemon at all (`roboticus media transcribe`), so the transcriber requires
		// the endpoint to attest the pinned artifact before it sends any audio.
		WhisperSidecarEnable:  cfg.Voice.WhisperSidecarEnable,
		WhisperSidecarBaseURL: llm.WhisperSidecarBaseURL(),
		WhisperSidecarSpec:    cfg.Voice.WhisperSidecarSpec(),
		FFmpegPath:            cfg.Voice.FFmpegPath,
		InputDeviceID:         cfg.Voice.InputDeviceID,
		OutputDeviceID:        cfg.Voice.OutputDeviceID,
		RuntimeDir:            core.InstanceDir(&cfg),
		SampleRate:            cfg.Voice.SampleRate,
		MinConfidence:         cfg.Voice.MinConfidence,
		StreamSentences:       cfg.Voice.StreamSentences,
		StreamMinChars:        cfg.Voice.StreamMinChars,
		SpeechStyle:           cfg.Voice.SpeechStyle,
		APIBaseURL:            cfg.Voice.APIBaseURL,
	}
	// The key comes from the keystore through the lookup names the LLM providers use. It was
	// hard-coded empty, so the OpenAI backend sent no key and every transcription failed 401.
	if stt, tts := out.openAIRoles(); stt || tts {
		out.APIKey = llm.ResolveProviderKey(openAIKeyProvider)
	}
	return out
}

type TranscriptionRequest struct {
	Audio         []byte
	Format        AudioFormat
	SourceChannel string
	StorageRef    string
	Filename      string
	ContentType   string
}

type TranscriptionResult struct {
	Text          string        `json:"text"`
	Language      string        `json:"language,omitempty"`
	Duration      float64       `json:"duration,omitempty"`
	Confidence    float64       `json:"confidence"`
	Backend       string        `json:"backend"`
	Model         string        `json:"model,omitempty"`
	Latency       time.Duration `json:"latency,omitempty"`
	Format        AudioFormat   `json:"format,omitempty"`
	SourceChannel string        `json:"source_channel,omitempty"`
}

type SynthesisRequest struct {
	Text          string
	Format        AudioFormat
	Voice         string
	SourceChannel string
}

type SynthesisResult struct {
	Audio         []byte        `json:"-"`
	Backend       string        `json:"backend"`
	Model         string        `json:"model,omitempty"`
	Voice         string        `json:"voice,omitempty"`
	Latency       time.Duration `json:"latency,omitempty"`
	Format        AudioFormat   `json:"format,omitempty"`
	SourceChannel string        `json:"source_channel,omitempty"`
}

type RecordingRequest struct {
	DeviceID string
	Duration time.Duration
	Format   AudioFormat
	Filename string
}

type RecordingResult struct {
	Audio    []byte        `json:"-"`
	DeviceID string        `json:"device_id"`
	Format   AudioFormat   `json:"format"`
	Latency  time.Duration `json:"latency,omitempty"`
	Filename string        `json:"filename,omitempty"`
}

type Error struct {
	Class string
	Err   error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return e.Class
	}
	return e.Class + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func classify(class string, err error) error {
	return &Error{Class: class, Err: err}
}

type Transcriber interface {
	Transcribe(ctx context.Context, req TranscriptionRequest) (*TranscriptionResult, error)
}

type Synthesizer interface {
	Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error)
}

// normalizeLocalBackend resolves the generic "local" speech backend to the engine that
// actually has a binary on this platform. whisper.cpp publishes no macOS whisper-server,
// so on darwin the local speech-to-text engine is Apple's on-device recognizer (the
// first-party helper); everywhere else it stays whisper.cpp. goos is a parameter, not
// runtime.GOOS read inline, so the platform gate is testable by injection.
func normalizeLocalBackend(goos string) string {
	if goos == "darwin" {
		return BackendMacOSSpeech
	}
	return BackendWhisperCPP
}

func NormalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", BackendOpenAI, BackendAliasCloud:
		return BackendOpenAI
	case BackendAliasLocal:
		// The generic "local" choice is whatever local engine this platform can run. A
		// caller who NAMES whisper (below) is not platform-gated: naming the engine is an
		// explicit choice this must not override.
		return normalizeLocalBackend(runtime.GOOS)
	case BackendAliasWhisperCPPBare, BackendAliasWhisperCPPDash, BackendWhisperCPP, BackendAliasLocalWhisper:
		return BackendWhisperCPP
	case BackendPiper, BackendAliasPiperTTS:
		return BackendPiper
	case BackendMacOSSay, BackendAliasDarwinSay, BackendAliasSay:
		return BackendMacOSSay
	case BackendMacOSSpeech, BackendAliasMacOSSpeechDash, BackendAliasDarwinSpeech:
		return BackendMacOSSpeech
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func DefaultConfig(cfg Config) Config {
	cfg.STTBackend = NormalizeBackend(cfg.STTBackend)
	cfg.TTSBackend = NormalizeBackend(cfg.TTSBackend)
	if cfg.STTModel == "" {
		cfg.STTModel = DefaultSTTModel
	}
	if cfg.TTSBackend == BackendPiper || cfg.TTSBackend == BackendMacOSSay {
		if cfg.TTSModel == DefaultTTSModel {
			cfg.TTSModel = ""
		}
		if cfg.TTSVoice == DefaultTTSVoice {
			cfg.TTSVoice = ""
		}
	} else if cfg.TTSModel == "" {
		cfg.TTSModel = DefaultTTSModel
	}
	if cfg.TTSVoice == "" && cfg.TTSBackend != BackendPiper && cfg.TTSBackend != BackendMacOSSay {
		cfg.TTSVoice = DefaultTTSVoice
	}
	if cfg.SampleRate == 0 {
		cfg.SampleRate = DefaultSampleRate
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = DefaultAPIBaseURL
	}
	return cfg
}

func AudioContentPart(req TranscriptionRequest, result *TranscriptionResult) llm.ContentPart {
	name := req.Filename
	if name == "" {
		name = DefaultVoiceInputName + "." + string(req.Format)
	}
	return llm.ContentPart{
		Type:       llm.ContentPartAudioRef,
		Name:       name,
		MediaType:  firstNonEmpty(req.ContentType, AudioMediaTypePrefix+string(req.Format)),
		SizeBytes:  int64(len(req.Audio)),
		Source:     firstNonEmpty(req.SourceChannel, DefaultSourceChannel),
		Provenance: llm.ProvenanceUserSupplied,
		StorageRef: firstNonEmpty(req.StorageRef, CurrentTurnStorageRef),
		Consent:    llm.ConsentGranted,
		Retention:  llm.RetentionEphemeral,
		Text:       transcriptSummary(result),
		Backend:    transcriptBackend(result),
		Model:      transcriptModel(result),
	}
}

// transcriptBackend and transcriptModel surface the STT engine that produced a
// transcript onto the content part, so a turn record names the engine instead of
// discarding it. They are nil-safe: an absent result names no engine.
func transcriptBackend(result *TranscriptionResult) string {
	if result == nil {
		return ""
	}
	return result.Backend
}

func transcriptModel(result *TranscriptionResult) string {
	if result == nil {
		return ""
	}
	return result.Model
}

func transcriptSummary(result *TranscriptionResult) string {
	if result == nil || strings.TrimSpace(result.Text) == "" {
		return ""
	}
	return fmt.Sprintf("Audio transcript: %s", strings.TrimSpace(result.Text))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
