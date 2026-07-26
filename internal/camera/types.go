package camera

import (
	"context"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

const (
	DefaultProvider     = core.DefaultCameraProvider
	ProviderFFmpegAVF   = "ffmpeg_avfoundation"
	ProviderImageSnap   = "imagesnap"
	DefaultFrameName    = "camera-frame"
	DefaultFrameMime    = llm.MediaTypeImageJPEG
	FrameDimensionFmt   = "%dx%d"
	EphemeralStorageFmt = llm.EphemeralCameraStoragePrefix + "%d"

	FailureDisabled       = "disabled"
	FailureConsentDenied  = "consent_denied"
	FailureUnavailable    = "unavailable"
	FailureUnsupported    = "unsupported"
	FailureInvalidRequest = "invalid_request"
	FailureCaptureFailed  = "capture_failed"
	FailureOversized      = "oversized"

	ConsentAliasAllow   = "allow"
	ConsentAliasAllowed = "allowed"
	ConsentAliasYes     = "yes"
	ConsentAliasDeny    = "deny"
	ConsentAliasNo      = "no"
)

type Config struct {
	Enabled          bool
	DefaultProvider  string
	DefaultDeviceID  string
	RequireConsent   bool
	MaxCaptureBytes  int64
	DefaultRetention string
	// FFmpegPath overrides ffmpeg executable resolution; empty resolves from PATH.
	FFmpegPath string
}

type CaptureRequest struct {
	Provider    string
	DeviceID    string
	Source      string
	RequestedBy string
	Channel     string
	Purpose     string
	Consent     string
	Retention   string
	MaxBytes    int64
}

type Frame struct {
	Data        []byte
	ContentType string
	StorageRef  string
	Width       int
	Height      int
	CapturedAt  time.Time
	Source      string
	Provider    string
	DeviceID    string
}

type CaptureResult struct {
	Frame       Frame
	ContentPart llm.ContentPart
	Latency     time.Duration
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

type Provider interface {
	Capture(ctx context.Context, req CaptureRequest) (*Frame, error)
}

func classify(class string, err error) error {
	return &Error{Class: class, Err: err}
}

func DefaultConfig(cfg Config) Config {
	if strings.TrimSpace(cfg.DefaultProvider) == "" {
		cfg.DefaultProvider = DefaultProvider
	}
	if cfg.MaxCaptureBytes == 0 {
		cfg.MaxCaptureBytes = core.DefaultCameraMaxBytes
	}
	if strings.TrimSpace(cfg.DefaultRetention) == "" {
		cfg.DefaultRetention = core.DefaultCameraRetention
	}
	return cfg
}

func normalizeConsent(consent string) string {
	switch strings.ToLower(strings.TrimSpace(consent)) {
	case "", llm.ConsentUnknown:
		return llm.ConsentUnknown
	case llm.ConsentGranted, ConsentAliasAllow, ConsentAliasAllowed, ConsentAliasYes:
		return llm.ConsentGranted
	case llm.ConsentDenied, ConsentAliasDeny, ConsentAliasNo:
		return llm.ConsentDenied
	default:
		return strings.ToLower(strings.TrimSpace(consent))
	}
}

func normalizeRetention(retention string, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(retention)) {
	case "":
		return fallback
	case llm.RetentionUnknown, llm.RetentionEphemeral, llm.RetentionPersisted, llm.RetentionRedacted:
		return strings.ToLower(strings.TrimSpace(retention))
	default:
		return strings.ToLower(strings.TrimSpace(retention))
	}
}

func validateRetention(retention string) error {
	switch retention {
	case llm.RetentionUnknown, llm.RetentionEphemeral, llm.RetentionPersisted, llm.RetentionRedacted:
		return nil
	default:
		return classify(FailureInvalidRequest, fmt.Errorf("unsupported retention decision %q", retention))
	}
}
