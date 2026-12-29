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
