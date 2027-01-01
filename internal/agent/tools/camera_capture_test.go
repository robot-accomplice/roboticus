package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/camera"
	"roboticus/internal/llm"
)

const testCameraFrame = "jpeg-bytes"

type fakeCameraProvider struct {
	frame *camera.Frame
	err   error
}

func (f fakeCameraProvider) Capture(context.Context, camera.CaptureRequest) (*camera.Frame, error) {
	return f.frame, f.err
}

func enabledCameraService(provider camera.Provider) *camera.Service {
	return camera.NewService(camera.Config{Enabled: true, RequireConsent: true}, map[string]camera.Provider{
		camera.DefaultProvider: provider,
	})
}

// TestCameraCaptureTool_ReturnsFrameAsImageContentPart proves the tool delivers the
// captured frame into context as an inline image ContentPart, the same shape a
// user-sent image carries, so an agent-taken photo is the same kind of thing
// downstream. It must reuse the camera service's single conversion, not a second one.
func TestCameraCaptureTool_ReturnsFrameAsImageContentPart(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{frame: &camera.Frame{
		Data:        []byte(testCameraFrame),
		ContentType: llm.MediaTypeImageJPEG,
		Width:       640,
		Height:      480,
		DeviceID:    "front",
	}}))

	// ConsentConfirmed: an approved capture. The service requires consent, so this exercises the
	// granted path; the not-confirmed path is pinned by TestCameraCaptureTool_UnconfirmedConsentIsBlocked.
	result, err := tool.Execute(context.Background(), `{"purpose":"user asked for a snapshot"}`, &Context{ConsentConfirmed: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(result.ContentParts) != 1 {
		t.Fatalf("expected exactly one content part, got %d", len(result.ContentParts))
	}
	part := result.ContentParts[0]
	if part.Type != llm.ContentPartCameraFrame {
		t.Fatalf("content part type = %q, want %q", part.Type, llm.ContentPartCameraFrame)
	}
	want := base64.StdEncoding.EncodeToString([]byte(testCameraFrame))
	if part.Data != want {
		t.Fatalf("content part must inline the frame bytes as base64; got %q want %q", part.Data, want)
	}
	if part.MediaType != llm.MediaTypeImageJPEG {
		t.Fatalf("content part media type = %q, want %q", part.MediaType, llm.MediaTypeImageJPEG)
	}
	if part.Provenance != llm.ProvenanceAgentCaptured {
		t.Fatalf("content part provenance = %q, want %q", part.Provenance, llm.ProvenanceAgentCaptured)
	}
	if err := llm.ValidateContentPart(part); err != nil {
		t.Fatalf("ValidateContentPart: %v", err)
	}
	if result.Outcome != OutcomeSuccess {
		t.Fatalf("outcome = %v, want success", result.Outcome)
	}
}

// TestCameraCaptureTool_RecordsProviderAndLatencyMetadata proves the capture's
// serving provider and latency reach the tool_calls ledger as typed metadata. The
// Architext node claims the ledger records "the frame's provider ... and latency",
// but neither value appears in the free-text Output, so absent Result.Metadata
// would leave an RCA unable to tell which backend served a call or how long it took.
func TestCameraCaptureTool_RecordsProviderAndLatencyMetadata(t *testing.T) {
	// A deterministic clock that advances a fixed 50ms between the two reads
	// Service.Capture makes, so the recorded latency is a known non-zero value. This
	// pins that the tool copies the measured latency into the ledger rather than a
	// hardcoded zero, which a bare presence-of-key check could not catch (latency_ms
	// has no omitempty, so the key serializes even for a zero value).
	const wantLatencyMs = 50
	ticks := []time.Time{time.Unix(0, 0), time.Unix(0, int64(wantLatencyMs)*int64(time.Millisecond))}
	tick := 0
	clock := func() time.Time {
		now := ticks[tick]
		if tick < len(ticks)-1 {
			tick++
		}
		return now
	}
	svc := camera.NewService(camera.Config{Enabled: true, RequireConsent: true}, map[string]camera.Provider{
		camera.DefaultProvider: fakeCameraProvider{frame: &camera.Frame{
			Data:        []byte(testCameraFrame),
			ContentType: llm.MediaTypeImageJPEG,
			Provider:    camera.ProviderImageSnap,
			DeviceID:    "front",
		}},
	}, camera.WithClock(clock))
	tool := NewCameraCaptureTool(svc)

	result, err := tool.Execute(context.Background(), `{}`, &Context{ConsentConfirmed: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(result.Metadata) == 0 {
		t.Fatal("capture must record typed metadata; the ledger has no other channel for provider/latency")
	}
	var meta cameraCaptureMetadata
	if err := json.Unmarshal(result.Metadata, &meta); err != nil {
		t.Fatalf("metadata is not valid JSON: %v (%s)", err, result.Metadata)
	}
	if meta.Provider != camera.ProviderImageSnap {
		t.Fatalf("metadata.provider = %q, want %q so an RCA can tell which backend served the frame", meta.Provider, camera.ProviderImageSnap)
	}
	if meta.LatencyMs != wantLatencyMs {
		t.Fatalf("metadata.latency_ms = %d, want %d so the capture duration is reconstructable, not a hardcoded zero", meta.LatencyMs, wantLatencyMs)
	}
}

// TestCameraCaptureTool_CaptureErrorFailsLoud proves a provider/capture failure is
// surfaced as a clear tool error and never a fabricated or empty frame.
func TestCameraCaptureTool_CaptureErrorFailsLoud(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{err: errors.New("device busy")}))
	// ConsentConfirmed so the call reaches the provider; this test is about a provider failure being
	// surfaced, not the consent gate (which is pinned separately).
	result, err := tool.Execute(context.Background(), `{}`, &Context{ConsentConfirmed: true})
	if err == nil {
		t.Fatalf("expected a capture error, got result %#v", result)
	}
	if result != nil {
		t.Fatalf("must not return a frame on failure, got %#v", result)
	}
}

// TestCameraCaptureTool_DisabledServiceFailsLoud proves a disabled or absent camera
// returns a clear error rather than a blank frame.
func TestCameraCaptureTool_DisabledServiceFailsLoud(t *testing.T) {
	disabled := camera.NewService(camera.Config{Enabled: false}, nil)
	tool := NewCameraCaptureTool(disabled)
	result, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err == nil {
		t.Fatalf("disabled camera must fail loud, got result %#v", result)
	}

	nilTool := NewCameraCaptureTool(nil)
	if _, err := nilTool.Execute(context.Background(), `{}`, &Context{}); err == nil {
		t.Fatalf("nil camera service must fail loud")
	}
}

// TestCameraCaptureTool_UnconfirmedConsentIsBlocked pins that camera.require_consent is a LIVE gate,
// not a gated empty seam. Before the fix the tool hardcoded Consent=granted on every call, so the
// service's `require_consent && consent != granted` check could never fire: an operator who set
// require_consent=true (or relied on its default) to block unattended captures was protected by
// nothing. Here the capture arrives with NO interactive confirmation (ConsentConfirmed:false, the
// approvals-disabled case the boot advisory names) against a require_consent service, and it must be
// REFUSED. Reverting the tool to hardcode ConsentGranted makes this capture succeed -> RED.
func TestCameraCaptureTool_UnconfirmedConsentIsBlocked(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{frame: &camera.Frame{
		Data:        []byte(testCameraFrame),
		ContentType: llm.MediaTypeImageJPEG,
	}}))

	// No ConsentConfirmed: the framework warn-and-proceeded (approvals disabled), so no human
	// confirmed THIS capture. require_consent must then block it.
	result, err := tool.Execute(context.Background(), `{}`, &Context{})
	if err == nil {
		t.Fatalf("a capture with no confirmed consent must be refused when require_consent is set; got result %#v", result)
	}
	if result != nil {
		t.Fatalf("a refused capture must return no frame, got %#v", result)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "consent") {
		t.Fatalf("the refusal must name consent so an operator can see the gate fired, got %q", err)
	}
}

// TestCameraCaptureTool_ConfirmedConsentSubmitsGranted pins the other half: when an interactive gate
// really cleared the call (ConsentConfirmed:true), the tool submits granted consent and the capture
// proceeds through a require_consent service, with the granted consent recorded on the frame's content
// part so the audit trail reflects a real per-capture approval.
func TestCameraCaptureTool_ConfirmedConsentSubmitsGranted(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{frame: &camera.Frame{
		Data:        []byte(testCameraFrame),
		ContentType: llm.MediaTypeImageJPEG,
	}}))

	result, err := tool.Execute(context.Background(), `{}`, &Context{ConsentConfirmed: true})
	if err != nil {
		t.Fatalf("a confirmed capture must proceed, got %v", err)
	}
	if result.ContentParts[0].Consent != llm.ConsentGranted {
		t.Fatalf("a confirmed capture must record granted consent on the frame, got %q", result.ContentParts[0].Consent)
	}
}

// TestCameraCaptureTool_ContractSurface pins the model-facing name, approval-routing
// risk, and that the schema documents the optional device selector.
func TestCameraCaptureTool_ContractSurface(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{frame: &camera.Frame{Data: []byte(testCameraFrame)}}))
	if tool.Name() != "camera_capture" {
		t.Fatalf("Name() = %q, want camera_capture", tool.Name())
	}
	if tool.Risk() != RiskDangerous {
		t.Fatalf("Risk() = %v, want RiskDangerous so it routes through the authority/approval gate", tool.Risk())
	}
	schema := string(tool.ParameterSchema())
	if !strings.Contains(schema, "device") {
		t.Fatalf("schema should document the optional device selector: %s", schema)
	}
	if strings.TrimSpace(tool.Description()) == "" {
		t.Fatalf("Description must not be empty")
	}
}
