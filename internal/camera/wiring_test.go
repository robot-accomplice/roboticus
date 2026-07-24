package camera

import (
	"context"
	"encoding/base64"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// TestEmbeddedContentPart_InlinesFrameBytes proves the single frame->inline-image
// conversion: the reference ContentPart the service records keeps no raw bytes, but
// EmbeddedContentPart returns the same part with the frame inlined as base64 so a
// vision model receives the image itself. Both the media CLI and the camera_capture
// tool depend on this one conversion, so an agent-taken photo and a user-sent one
// reach the model as the same kind of inline image.
func TestEmbeddedContentPart_InlinesFrameBytes(t *testing.T) {
	svc := NewService(Config{Enabled: true, RequireConsent: true}, map[string]Provider{
		DefaultProvider: fakeProvider{frame: &Frame{
			Data:        []byte(testFramePayload),
			ContentType: llm.MediaTypeImageJPEG,
			Width:       640,
			Height:      480,
			DeviceID:    "front",
		}},
	})
	result, err := svc.Capture(context.Background(), CaptureRequest{
		Consent:   llm.ConsentGranted,
		Retention: llm.RetentionEphemeral,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if result.ContentPart.Data != "" {
		t.Fatalf("reference content part must not inline raw frame data")
	}
	embedded := result.EmbeddedContentPart()
	if embedded.Type != llm.ContentPartCameraFrame {
		t.Fatalf("embedded type = %q, want %q", embedded.Type, llm.ContentPartCameraFrame)
	}
	want := base64.StdEncoding.EncodeToString([]byte(testFramePayload))
	if embedded.Data != want {
		t.Fatalf("embedded data = %q, want base64 of frame bytes %q", embedded.Data, want)
	}
	if embedded.MediaType != llm.MediaTypeImageJPEG {
		t.Fatalf("embedded media type = %q, want %q", embedded.MediaType, llm.MediaTypeImageJPEG)
	}
	if embedded.Consent != llm.ConsentGranted || embedded.Retention != llm.RetentionEphemeral {
		t.Fatalf("embedded part dropped capture policy: %#v", embedded)
	}
	if err := llm.ValidateContentPart(embedded); err != nil {
		t.Fatalf("ValidateContentPart(embedded): %v", err)
	}
	// The reference part is unchanged by the inline projection (no aliasing surprise).
	if result.ContentPart.Data != "" {
		t.Fatalf("EmbeddedContentPart mutated the recorded reference part")
	}
}

// TestEmbeddedContentPart_StorageRefOnlyFrameStaysReference proves a capture that
// carries only a storage reference (no bytes) is projected byte-for-byte unchanged
// rather than inlining an empty data field, which would be a fabricated-empty-image.
//
// The reference part's MediaType is deliberately set to differ from the frame's
// ContentType so the no-bytes guard is observable: dropping it would fall through to
// the inline path and reassign MediaType from the frame (base64 of empty bytes is
// itself "", so the Data field alone cannot witness the guard). The projection must
// touch nothing when there are no bytes.
func TestEmbeddedContentPart_StorageRefOnlyFrameStaysReference(t *testing.T) {
	const referenceMediaType = "image/png"
	reference := llm.ContentPart{
		Type:       llm.ContentPartCameraFrame,
		Name:       "camera-frame",
		MediaType:  referenceMediaType,
		StorageRef: "ephemeral://camera/stored",
		Provenance: llm.ProvenanceAgentCaptured,
		Consent:    llm.ConsentGranted,
		Retention:  llm.RetentionEphemeral,
	}
	result := CaptureResult{
		Frame:       Frame{StorageRef: "ephemeral://camera/stored", ContentType: llm.MediaTypeImageJPEG},
		ContentPart: reference,
	}
	embedded := result.EmbeddedContentPart()
	if embedded.Data != "" {
		t.Fatalf("storage-ref-only frame must not inline empty data, got %q", embedded.Data)
	}
	if embedded != reference {
		t.Fatalf("storage-ref-only frame must be projected unchanged; got %#v, want %#v", embedded, reference)
	}
	if embedded.StorageRef == "" {
		t.Fatalf("storage-ref-only frame must retain its reference")
	}
}

func TestNormalizeProviderName(t *testing.T) {
	cases := map[string]string{
		"":                ProviderFFmpegAVF,
		"runtime":         ProviderFFmpegAVF,
		"  RUNTIME  ":     ProviderFFmpegAVF,
		ProviderFFmpegAVF: ProviderFFmpegAVF,
		ProviderImageSnap: ProviderImageSnap,
		"IMAGESNAP":       ProviderImageSnap,
	}
	for in, want := range cases {
		if got := normalizeProviderName(in); got != want {
			t.Fatalf("normalizeProviderName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildProvider_UnsupportedProviderFailsLoud(t *testing.T) {
	name, provider, err := BuildProvider("not-a-real-provider", "", "")
	if err == nil {
		t.Fatalf("BuildProvider unsupported = (%q, %v, nil), want error", name, provider)
	}
	if provider != nil {
		t.Fatalf("BuildProvider must not return a provider on error, got %#v", provider)
	}
}

func TestNewConfiguredService_UnsupportedProviderFailsLoud(t *testing.T) {
	svc, err := NewConfiguredService(Config{Enabled: true, DefaultProvider: "not-a-real-provider"})
	if err == nil {
		t.Fatalf("NewConfiguredService unsupported = (%v, nil), want error", svc)
	}
	if svc != nil {
		t.Fatalf("NewConfiguredService must not return a service on error, got %#v", svc)
	}
}

func TestConfigFromCore_MapsAllFields(t *testing.T) {
	cc := core.CameraConfig{
		Enabled:          true,
		DefaultProvider:  "imagesnap",
		DefaultDeviceID:  "front",
		RequireConsent:   true,
		MaxCaptureBytes:  4242,
		DefaultRetention: core.CameraRetentionPersisted,
	}
	got := ConfigFromCore(cc)
	if !got.Enabled || got.DefaultProvider != "imagesnap" || got.DefaultDeviceID != "front" ||
		!got.RequireConsent || got.MaxCaptureBytes != 4242 || got.DefaultRetention != core.CameraRetentionPersisted {
		t.Fatalf("ConfigFromCore did not map fields faithfully: %#v", got)
	}
}
