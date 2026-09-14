// Package audiocapture puts microphone capture behind a streaming provider
// interface so ffmpeg is one implementation of many rather than a hardcoded
// dependency. The interface yields a channel of PCM frames (not a one-shot
// recording) so a listen loop can pull frames continuously, and its options
// are provider-agnostic (device, sample rate, channels) so a future native or
// minimal-build capture backend can implement the same contract. Anything
// ffmpeg-specific lives in the ffmpeg provider, never in this interface or the
// Service.
package audiocapture

import (
	"context"
	"fmt"
	"strings"
)

const (
	// ProviderFFmpegAVFoundation names the ffmpeg avfoundation capture backend.
	ProviderFFmpegAVFoundation = "ffmpeg_avfoundation"
	// DefaultProvider is the capture backend used when a request names none.
	DefaultProvider = ProviderFFmpegAVFoundation

	// DefaultSampleRateHz is the capture sample rate used when a request and
	// the service config both leave it unset.
	DefaultSampleRateHz = 16000
	// DefaultChannels is the capture channel count used when a request and the
	// service config both leave it unset (mono).
	DefaultChannels = 1

	// FailureDisabled means audio capture is turned off in config.
	FailureDisabled = "disabled"
	// FailureUnavailable means the selected provider or its backend is absent.
	FailureUnavailable = "unavailable"
	// FailureBackendFailed means the capture backend failed to start.
	FailureBackendFailed = "backend_failed"
)

// Frame is one chunk of raw little-endian signed 16-bit PCM audio pulled from a
// streaming capture provider. It is provider-agnostic: a native capture backend
// fills the same struct as the ffmpeg backend.
type Frame struct {
	PCM []byte
}

// StreamOptions are the provider-agnostic capture parameters handed to a
// Provider. Nothing here is ffmpeg-specific, so a native or minimal-build
// provider can honor the same options.
type StreamOptions struct {
	DeviceID     string
	SampleRateHz int
	Channels     int
}

// StreamRequest is a Service-level capture request. Provider selects the
// registered backend by name; the remaining fields become StreamOptions after
// defaults are applied. Provider selection is a Service concern and is never
// passed across the Provider boundary.
type StreamRequest struct {
	Provider     string
	DeviceID     string
	SampleRateHz int
	Channels     int
}

// Provider is a streaming microphone capture backend. Stream starts capture and
// returns a channel of PCM frames that is closed when capture stops (context
// cancelled or the source ends), plus a single error for start-up failures such
// as a missing backend. It is deliberately not a one-shot recording: the listen
// loop pulls frames continuously. On a start-up error the returned channel is
// nil, never a silently-empty stream.
type Provider interface {
	Stream(ctx context.Context, opts StreamOptions) (<-chan Frame, error)
}

// Config configures the audio capture Service. Defaults are provider-agnostic;
// an empty DefaultDeviceID means each provider selects its own default device.
type Config struct {
	Enabled             bool
	DefaultProvider     string
	DefaultDeviceID     string
	DefaultSampleRateHz int
	DefaultChannels     int
}

// Service selects a registered streaming capture provider by name and applies
// provider-agnostic defaults before delegating to it.
type Service struct {
	cfg       Config
	providers map[string]Provider
}

// NewService builds a Service from config and a name-keyed provider map,
// mirroring internal/camera.NewService. Nil or blank-named providers are
// dropped; names are lowercased for case-insensitive selection.
func NewService(cfg Config, providers map[string]Provider) *Service {
	cfg = defaultConfig(cfg)
	copied := make(map[string]Provider, len(providers))
	for name, provider := range providers {
		if strings.TrimSpace(name) == "" || provider == nil {
			continue
		}
		copied[strings.ToLower(strings.TrimSpace(name))] = provider
	}
	return &Service{cfg: cfg, providers: copied}
}

// Stream selects the requested (or default) provider, applies provider-agnostic
// defaults, and returns its PCM frame channel. It fails loud: a disabled
// service, an unknown provider, and a provider start-up failure each return a
// typed error and a nil channel rather than a silently-empty stream.
func (s *Service) Stream(ctx context.Context, req StreamRequest) (<-chan Frame, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("audio capture service is nil"))
	}
	if !s.cfg.Enabled {
		return nil, classify(FailureDisabled, fmt.Errorf("audio capture is disabled"))
	}
	name := strings.ToLower(strings.TrimSpace(firstNonEmpty(req.Provider, s.cfg.DefaultProvider)))
	provider := s.providers[name]
	if provider == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("audio capture provider %q is unavailable", name))
	}
	opts := StreamOptions{
		DeviceID:     firstNonEmpty(req.DeviceID, s.cfg.DefaultDeviceID),
		SampleRateHz: firstNonZero(req.SampleRateHz, s.cfg.DefaultSampleRateHz, DefaultSampleRateHz),
		Channels:     firstNonZero(req.Channels, s.cfg.DefaultChannels, DefaultChannels),
	}
	return provider.Stream(ctx, opts)
}

func defaultConfig(cfg Config) Config {
	if strings.TrimSpace(cfg.DefaultProvider) == "" {
		cfg.DefaultProvider = DefaultProvider
	}
	if cfg.DefaultSampleRateHz == 0 {
		cfg.DefaultSampleRateHz = DefaultSampleRateHz
	}
	if cfg.DefaultChannels == 0 {
		cfg.DefaultChannels = DefaultChannels
	}
	return cfg
}

// Error is a typed capture failure carrying a stable class and the underlying
// cause, mirroring internal/camera.Error so callers can branch on the class and
// still unwrap the actionable resolver error.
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

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func firstNonZero(values ...int) int {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}
