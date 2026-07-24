package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/camera"
	"roboticus/internal/llm"
)

// CameraCaptureTool lets the agent take a single still photo when the user asks it
// to, and only then.
//
// "On user direction only" is STRUCTURAL, not a policy the model must remember: there
// is no capture path that runs without a tool call, and the tool is approval-gated
// like any other state-touching tool (it declares RiskDangerous so the authority gate
// routes it through approval; it is not special-cased). The captured frame enters the
// model's context as an inline image ContentPart, the same representation a user-sent
// image carries, by reusing the camera service's single frame-to-ContentPart
// conversion rather than duplicating the base64/mime logic.
type CameraCaptureTool struct {
	svc *camera.Service
}

// NewCameraCaptureTool wraps a runtime camera.Service as an agent tool.
func NewCameraCaptureTool(svc *camera.Service) *CameraCaptureTool {
	return &CameraCaptureTool{svc: svc}
}

func (t *CameraCaptureTool) Name() string { return "camera_capture" }

func (t *CameraCaptureTool) Description() string {
	return "Take a single still photo from the device camera when the user has asked you to, and add it to the conversation as an image you can then see and reason about. Use this only in response to a user request for a photo or for the camera's view; it captures one frame, not video, and there is no way to capture without calling it. It is approval-gated. If no camera is available or the capture fails, it returns a clear error rather than a blank image."
}

func (t *CameraCaptureTool) Risk() RiskLevel { return RiskDangerous }

func (t *CameraCaptureTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"device":{"type":"string","description":"Optional camera device identifier; omit to use the configured default camera"},"provider":{"type":"string","description":"Optional capture provider override; omit to use the configured default"},"purpose":{"type":"string","description":"Optional short reason for the capture, recorded for the audit trail"}},"required":[]}`)
}

func (t *CameraCaptureTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if t.svc == nil {
		return nil, fmt.Errorf("camera capture is unavailable: no camera service is configured")
	}
	var args struct {
		Device   string `json:"device"`
		Provider string `json:"provider"`
		Purpose  string `json:"purpose"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid params: %w", err)
		}
	}

	req := camera.CaptureRequest{
		Provider: args.Provider,
		DeviceID: args.Device,
		Purpose:  strings.TrimSpace(args.Purpose),
		// Reaching Execute means the loop's approval gate already cleared this
		// state-touching tool. That operator approval IS the capture consent, so the
		// request is submitted as granted; the service still fails loud on a disabled
		// camera, a missing provider, or a capture error.
		Consent: llm.ConsentGranted,
	}
	if tctx != nil {
		req.RequestedBy = firstNonEmpty(tctx.AgentID, tctx.AgentName)
		req.Channel = tctx.Channel
	}

	result, err := t.svc.Capture(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("camera capture failed: %w", err)
	}

	part := result.EmbeddedContentPart()
	summary := fmt.Sprintf("Captured a %s camera frame (%d bytes)", part.MediaType, len(result.Frame.Data))
	if result.Frame.Width > 0 && result.Frame.Height > 0 {
		summary = fmt.Sprintf("%s at %dx%d", summary, result.Frame.Width, result.Frame.Height)
	}
	if strings.TrimSpace(result.Frame.DeviceID) != "" {
		summary = fmt.Sprintf("%s from device %s", summary, result.Frame.DeviceID)
	}
	return &Result{
		Output:       summary + ".",
		ContentParts: []llm.ContentPart{part},
		Source:       "builtin",
		Outcome:      OutcomeSuccess,
	}, nil
}
