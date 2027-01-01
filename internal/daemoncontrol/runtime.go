package daemoncontrol

import (
	"context"
	"fmt"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/api"
)

const (
	runtimeQuiesceCommand = "runtime.sidecars.quiesce"
	runtimeResumeCommand  = "runtime.sidecars.resume"
)

// QuiesceRuntime asks the running daemon to stop its bundled llama-server
// sidecars (embedder + chat), freeing the files they mapped so `upgrade all` can
// replace embedder/bin in place — the DLL an open sidecar locks on Windows. It
// returns which sidecars the daemon stopped. The daemon arms an auto-resume
// safety timer, so a CLI that dies before calling ResumeRuntime still recovers.
func (c Client) QuiesceRuntime(ctx context.Context) ([]string, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-runtime-quiesce-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command: runtimeQuiesceCommand,
			Patch:   map[string]any{"request_id": requestID},
		}),
	}); err != nil {
		return nil, fmt.Errorf("send runtime quiesce: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read runtime quiesce response: %w", err)
		}
		if msg.Type != "runtime.sidecars.quiesce.response" && msg.Type != "runtime.sidecars.quiesce.error" {
			continue
		}
		data, _ := msg.Data.(map[string]any)
		if msg.Type == "runtime.sidecars.quiesce.error" {
			return nil, fmt.Errorf("%v", data["detail"])
		}
		return anyToStringSlice(data["quiesced"]), nil
	}
}

// ResumeRuntime asks the running daemon to relaunch the sidecars a prior
// QuiesceRuntime stopped, cancelling its auto-resume safety timer.
func (c Client) ResumeRuntime(ctx context.Context) error {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-runtime-resume-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command: runtimeResumeCommand,
			Patch:   map[string]any{"request_id": requestID},
		}),
	}); err != nil {
		return fmt.Errorf("send runtime resume: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return fmt.Errorf("read runtime resume response: %w", err)
		}
		if msg.Type != "runtime.sidecars.resume.response" && msg.Type != "runtime.sidecars.resume.error" {
			continue
		}
		if msg.Type == "runtime.sidecars.resume.error" {
			data, _ := msg.Data.(map[string]any)
			return fmt.Errorf("%v", data["detail"])
		}
		return nil
	}
}

// anyToStringSlice coerces a JSON-decoded array (of strings) into []string,
// since a control response arrives as []any after unmarshalling.
func anyToStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
