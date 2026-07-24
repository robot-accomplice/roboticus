package daemon

import (
	"context"
	"slices"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/camera"
	"roboticus/internal/core"
)

const cameraToolName = "camera_capture"

type stubCameraProvider struct{}

func (stubCameraProvider) Capture(context.Context, camera.CaptureRequest) (*camera.Frame, error) {
	return &camera.Frame{Data: []byte("jpeg")}, nil
}

// TestBuildCameraService_GatedOnEnable proves the tool's availability is decided by
// the camera enable flag and real provider availability, so "on user direction only"
// holds structurally: a disabled camera yields no service and therefore no tool, and
// an unavailable provider fails loud by not advertising a tool that cannot capture.
func TestBuildCameraService_GatedOnEnable(t *testing.T) {
	if svc := buildCameraService(core.CameraConfig{Enabled: false, DefaultProvider: camera.ProviderFFmpegAVF}); svc != nil {
		t.Fatalf("disabled camera must not build a service")
	}
	if svc := buildCameraService(core.CameraConfig{Enabled: true, DefaultProvider: "not-a-real-provider"}); svc != nil {
		t.Fatalf("unavailable provider must fail loud by returning no service")
	}
}

// TestRegisterCameraTool_RegistersApprovalRoutedTool proves the tool is discoverable
// when a camera service is present and absent when it is not, and that it declares a
// risk that routes it through the authority/approval gate like other state-touching
// tools (no special-casing).
func TestRegisterCameraTool_RegistersApprovalRoutedTool(t *testing.T) {
	absent := agent.NewToolRegistry()
	registerCameraTool(absent, nil)
	if slices.Contains(absent.Names(), cameraToolName) {
		t.Fatalf("no camera service must mean no camera_capture tool; got %v", absent.Names())
	}

	present := agent.NewToolRegistry()
	svc := camera.NewService(camera.Config{Enabled: true, RequireConsent: true}, map[string]camera.Provider{
		camera.DefaultProvider: stubCameraProvider{},
	})
	registerCameraTool(present, svc)
	if !slices.Contains(present.Names(), cameraToolName) {
		t.Fatalf("camera service present must register camera_capture; got %v", present.Names())
	}
	tool := present.Get(cameraToolName)
	if tool == nil {
		t.Fatalf("camera_capture not retrievable after registration")
	}
	if tool.Risk() < agenttools.RiskDangerous {
		t.Fatalf("camera_capture risk = %v, want >= RiskDangerous so approval routing applies", tool.Risk())
	}
}
