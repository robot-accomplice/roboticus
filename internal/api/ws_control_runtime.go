// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// handleRuntimeQuiesceControl stops the bundled llama-server sidecars so an
// `upgrade all` can replace embedder/bin in place (the DLL an open sidecar locks
// on Windows). It returns which sidecars were stopped so the CLI can log them.
// The daemon arms an auto-resume safety timer, so a CLI that dies before sending
// the resume still recovers.
func handleRuntimeQuiesceControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.QuiesceRuntimeForUpgrade == nil {
		return controlErrorWithRequest("runtime.sidecars.quiesce.error", "unavailable", "bundled-sidecar quiesce is unavailable on this daemon", nil, requestID)
	}
	quiesced := deps.QuiesceRuntimeForUpgrade(ctx)
	return ServerMessage{
		Type:      "runtime.sidecars.quiesce.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "quiesced": quiesced},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleRuntimeResumeControl relaunches the sidecars a prior quiesce stopped and
// cancels the daemon's auto-resume safety timer.
func handleRuntimeResumeControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.ResumeRuntimeForUpgrade == nil {
		return controlErrorWithRequest("runtime.sidecars.resume.error", "unavailable", "bundled-sidecar resume is unavailable on this daemon", nil, requestID)
	}
	deps.ResumeRuntimeForUpgrade()
	return ServerMessage{
		Type:      "runtime.sidecars.resume.response",
		Data:      map[string]any{wsFieldRequestID: requestID},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleEyesOpenControl launches (or relaunches) the standalone always-on-top
// /eyes window on demand from the dashboard.
func handleEyesOpenControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.LaunchEyesWindow == nil {
		return controlErrorWithRequest("eyes.open.error", "unavailable", "eyes window launcher is unavailable on this daemon", nil, requestID)
	}
	if err := deps.LaunchEyesWindow(); err != nil {
		return controlErrorWithRequest("eyes.open.error", "launch_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "eyes.open.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "launched": true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// KnownFaceSummary is the UI-safe summary of an enrolled face identity
// (omits raw 128-D embeddings and internal IDs).
type KnownFaceSummary struct {
	Name        string `json:"name"`
	SampleCount int    `json:"sample_count"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Thumbnail   string `json:"thumbnail,omitempty"`
}

// handleVisionFaceRememberControl enrolls the primary face currently visible on
// the live camera stream under the requested person name.
func handleVisionFaceRememberControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.RememberFace == nil {
		return controlErrorWithRequest("vision.face.remember.error", "unavailable", "face recognition service is unavailable on this daemon", nil, requestID)
	}
	name, _ := cmd.Patch["name"].(string)
	var targetBox *[4]float64
	if rawBox, ok := cmd.Patch["box"].([]any); ok && len(rawBox) == 4 {
		var b [4]float64
		valid := true
		for i := 0; i < 4; i++ {
			v, ok := rawBox[i].(float64)
			if !ok {
				valid = false
				break
			}
			b[i] = v
		}
		if valid {
			targetBox = &b
		}
	}
	msg, err := deps.RememberFace(ctx, name, targetBox)
	if err != nil {
		return controlErrorWithRequest("vision.face.remember.error", "enroll_failed", err.Error(), nil, requestID)
	}
	data := map[string]any{wsFieldRequestID: requestID, "message": msg}
	if deps.ListFaces != nil {
		data["faces"] = deps.ListFaces()
	}
	return ServerMessage{
		Type:      "vision.face.remember.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleVisionFaceListControl returns all enrolled face identities so the
// Vision UI can render a management list even when no face is in frame.
func handleVisionFaceListControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.ListFaces == nil {
		return controlErrorWithRequest("vision.face.list.error", "unavailable", "face recognition service is unavailable on this daemon", nil, requestID)
	}
	faces := deps.ListFaces()
	if faces == nil {
		faces = []KnownFaceSummary{}
	}
	return ServerMessage{
		Type:      "vision.face.list.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "faces": faces},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleVisionFaceForgetControl removes an enrolled face identity by name.
func handleVisionFaceForgetControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.ForgetFace == nil {
		return controlErrorWithRequest("vision.face.forget.error", "unavailable", "face recognition service is unavailable on this daemon", nil, requestID)
	}
	rawName, _ := cmd.Patch["name"].(string)
	name := strings.TrimSpace(rawName)
	if name == "" {
		return controlErrorWithRequest("vision.face.forget.error", "invalid_name", "person name is required", nil, requestID)
	}
	removed, err := deps.ForgetFace(name)
	if err != nil {
		return controlErrorWithRequest("vision.face.forget.error", "forget_failed", err.Error(), nil, requestID)
	}
	msg := fmt.Sprintf("No enrolled face found for %s", name)
	if removed {
		msg = fmt.Sprintf("Forgot face identity for %s", name)
	}
	data := map[string]any{
		wsFieldRequestID: requestID,
		"name":           name,
		"removed":        removed,
		"message":        msg,
	}
	if deps.ListFaces != nil {
		faces := deps.ListFaces()
		if faces == nil {
			faces = []KnownFaceSummary{}
		}
		data["faces"] = faces
	}
	return ServerMessage{
		Type:      "vision.face.forget.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
