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
// is no capture path that runs without a tool call. It declares RiskDangerous so the
// authority engine enforces it, and the daemon default-gates it (effectiveGatedTools,
// like browser_evaluate) whenever the camera runtime is enabled, so with approvals
// enabled reaching Execute means the operator approved this specific capture. The
// captured frame enters the model's context as an inline image ContentPart, the same
// representation a user-sent image carries, by reusing the camera service's single
// frame-to-ContentPart conversion rather than duplicating the base64/mime logic; a
// text-only provider connection (Anthropic/Google) cannot receive the image and is told
// so at the normalization boundary rather than shown a summary it would describe blind.
type CameraCaptureTool struct {
	svc *camera.Service
}

// NewCameraCaptureTool wraps a runtime camera.Service as an agent tool.
func NewCameraCaptureTool(svc *camera.Service) *CameraCaptureTool {
	return &CameraCaptureTool{svc: svc}
}

func (t *CameraCaptureTool) Name() string { return "camera_capture" }

func (t *CameraCaptureTool) Description() string {
	return "Take a single still photo from the device camera when the user has asked you to, and add it to the conversation as an image. On a vision-capable model connection you can then see and reason about it; on a text-only connection you are told the frame could not be delivered rather than being shown a picture that is not there, so never describe a photo you were not actually given. Use this only in response to a user request for a photo or for the camera's view; it captures one frame, not video, and there is no way to capture without calling it. It is approval-gated. If no camera is available or the capture fails, it returns a clear error rather than a blank image."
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

	// Submit the consent that was ACTUALLY obtained, never a hardcoded grant. Only an enabled
	// approval gate that cleared this specific call is a real per-capture human confirmation
	// (tctx.ConsentConfirmed); with approvals disabled the framework warn-and-proceeds and no human
	// confirmed THIS capture, so the tool submits unknown consent. That keeps camera.require_consent a
	// live gate: the service blocks the capture (require_consent && consent != granted) in exactly the
	// configuration the boot advisory names, instead of the gate being dead code the tool always
	// satisfies by claiming a grant it never received.
	consent := llm.ConsentUnknown
	if tctx != nil && tctx.ConsentConfirmed {
		consent = llm.ConsentGranted
	}
	req := camera.CaptureRequest{
		Provider: args.Provider,
		DeviceID: args.Device,
		Purpose:  strings.TrimSpace(args.Purpose),
		Consent:  consent,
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
	// The which-provider-served-it and how-long-it-took facts live only on the
	// camera service's result, not in the free-text summary. Record them as typed
	// metadata so an RCA of the tool_calls ledger can answer "which capture backend
	// (ffmpeg_avfoundation vs imagesnap) served this call and at what latency"
	// without string-scraping prose that never carried either value.
	metadata, err := json.Marshal(cameraCaptureMetadata{
		Provider:  result.Frame.Provider,
		DeviceID:  result.Frame.DeviceID,
		MediaType: part.MediaType,
		Width:     result.Frame.Width,
		Height:    result.Frame.Height,
		SizeBytes: len(result.Frame.Data),
		LatencyMs: result.Latency.Milliseconds(),
	})
	if err != nil {
		return nil, fmt.Errorf("camera capture metadata encode failed: %w", err)
	}
	return &Result{
		Output:       summary + ".",
		Metadata:     metadata,
		ContentParts: []llm.ContentPart{part},
		Source:       "builtin",
		Outcome:      OutcomeSuccess,
	}, nil
}

// cameraCaptureMetadata is the typed tool_calls-ledger record for a capture: the
// provider that served the frame and the capture latency come from the camera
// service and appear nowhere in the free-text Output, so they are preserved here.
type cameraCaptureMetadata struct {
	Provider  string `json:"provider,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	SizeBytes int    `json:"size_bytes"`
	LatencyMs int64  `json:"latency_ms"`
}
