// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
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
	return ServerMessage{
		Type:      "vision.face.remember.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "message": msg},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
