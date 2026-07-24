package tools

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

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

	result, err := tool.Execute(context.Background(), `{"purpose":"user asked for a snapshot"}`, &Context{})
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

// TestCameraCaptureTool_CaptureErrorFailsLoud proves a provider/capture failure is
// surfaced as a clear tool error and never a fabricated or empty frame.
func TestCameraCaptureTool_CaptureErrorFailsLoud(t *testing.T) {
	tool := NewCameraCaptureTool(enabledCameraService(fakeCameraProvider{err: errors.New("device busy")}))
	result, err := tool.Execute(context.Background(), `{}`, &Context{})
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
