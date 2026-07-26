package camera

import (
	"encoding/base64"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// EmbeddedContentPart returns the capture's canonical camera_frame ContentPart with
// the frame bytes inlined as base64 so a vision-capable model receives the image
// itself rather than only a reference to it.
//
// It is the single place the frame-to-inline-image conversion lives: both the media
// CLI's vision path and the camera_capture agent tool call it, so an agent-taken
// photo and a user-sent one reach the model as the same kind of inline image (the
// llm layer dispatches camera_frame and image_base64 identically). The service's
// recorded ContentPart deliberately keeps no raw bytes (it is a reference); this
// projection adds them on demand without mutating that reference. A capture that
// carries only a storage reference is returned unchanged, never inlined as an empty
// data field, so this can never hand a model a fabricated blank frame.
func (r *CaptureResult) EmbeddedContentPart() llm.ContentPart {
	part := r.ContentPart
	if len(r.Frame.Data) == 0 {
		return part
	}
	part.Data = base64.StdEncoding.EncodeToString(r.Frame.Data)
	if strings.TrimSpace(r.Frame.ContentType) != "" {
		part.MediaType = r.Frame.ContentType
	}
	return part
}

// ConfigFromCore maps the operator's core camera configuration onto the camera
// package's Config. It is the single core-to-service mapping, shared by the daemon
// tool wiring and the media CLI so the two cannot drift.
func ConfigFromCore(c core.CameraConfig) Config {
	return Config{
		Enabled:          c.Enabled,
		DefaultProvider:  c.DefaultProvider,
		DefaultDeviceID:  c.DefaultDeviceID,
		RequireConsent:   c.RequireConsent,
		MaxCaptureBytes:  c.MaxCaptureBytes,
		DefaultRetention: c.DefaultRetention,
		FFmpegPath:       c.FFmpegPath,
	}
}

// normalizeProviderName resolves a requested provider name to a concrete provider
// key. An empty value or the config's "runtime" placeholder selects the ffmpeg
// AVFoundation default (matching the media CLI's flag default); every other value
// passes through lowercased so the switch in BuildProvider can accept or reject it.
func normalizeProviderName(provider string) string {
	name := strings.ToLower(strings.TrimSpace(provider))
	if name == "" || name == DefaultProvider {
		return ProviderFFmpegAVF
	}
	return name
}

// BuildProvider constructs the concrete capture Provider named by provider, returning
// the canonical provider key it registered under. An empty value or the "runtime"
// placeholder selects the ffmpeg AVFoundation default; ffmpegPath and imageSnapPath
// optionally override executable resolution (empty resolves from PATH). It fails loud
// when the provider name is unsupported or the backing executable is unavailable, so a
// camera that cannot actually capture is never advertised as if it could.
func BuildProvider(provider, ffmpegPath, imageSnapPath string) (string, Provider, error) {
	name := normalizeProviderName(provider)
	switch name {
	case ProviderFFmpegAVF:
		p, err := NewFFmpegAVFoundationProvider(FFmpegAVFoundationConfig{ExecutablePath: ffmpegPath})
		if err != nil {
			return "", nil, err
		}
		return ProviderFFmpegAVF, p, nil
	case ProviderImageSnap:
		p, err := NewImageSnapProvider(ImageSnapConfig{ExecutablePath: imageSnapPath})
		if err != nil {
			return "", nil, err
		}
		return ProviderImageSnap, p, nil
	default:
		return "", nil, fmt.Errorf("unsupported camera provider %q", name)
	}
}

// NewConfiguredService builds a camera Service from cfg with the provider named by
// cfg.DefaultProvider constructed and registered under its concrete key. The ffmpeg
// executable resolves from cfg.FFmpegPath, falling back to PATH when it is empty. It
// fails loud when the provider is unsupported or its
// backing executable is unavailable, so the daemon advertises the camera_capture tool
// only when a capture can actually be performed.
func NewConfiguredService(cfg Config) (*Service, error) {
	cfg = DefaultConfig(cfg)
	name, provider, err := BuildProvider(cfg.DefaultProvider, cfg.FFmpegPath, "")
	if err != nil {
		return nil, err
	}
	// Register and resolve under the concrete key so Capture's default-provider lookup
	// (which keys on cfg.DefaultProvider) finds the provider instead of the "runtime"
	// placeholder, which no provider is ever registered under.
	cfg.DefaultProvider = name
	return NewService(cfg, map[string]Provider{name: provider}), nil
}
