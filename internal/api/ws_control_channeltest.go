// Code organization: part of package api, split from ws_control_capabilities.go by
// responsibility (the async round-trip channel "Test" surface) to honor the ~500-line cap.
package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"roboticus/internal/workspacestate"
)

func handleChannelTestControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	platform := stringFromPatch(cmd.Patch, "platform")
	if strings.TrimSpace(platform) == "" {
		platform = stringFromPatch(cmd.Patch, "channel")
	}
	result, err := workspacestate.TestChannelLive(context.Background(), deps.CurrentConfig(), deps.ChannelTester, platform)
	if errors.Is(err, workspacestate.ErrUnknownChannel) {
		return controlErrorWithRequest("channel.test.error", "unknown_channel", "unknown channel platform", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("channel.test.error", "test_failed", err.Error(), nil, requestID)
	}
	// The send is asynchronous: when a message went out we now await the operator's
	// reply. Push a channels snapshot so the dashboard renders the "waiting for your
	// reply" annotation + Cancel button from the live pending-test state.
	if result.Awaiting && deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type: "channel.test.response",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"result":         result,
			"platform":       result.Platform,
			"configured":     result.Configured,
			"enabled":        result.Enabled,
			"sent":           result.Sent,
			"recipient":      result.Recipient,
			"note":           result.Note,
			"awaiting":       result.Awaiting,
			"token":          result.Token,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleChannelTestCancelControl cancels an awaiting round-trip channel test for a
// platform (the dashboard Cancel button). It is a no-op-safe operation: cancelling
// when there is no awaiting test reports cancelled=false rather than erroring, so a
// double-click or a test that already confirmed/timed out does not surface a scary
// failure. On a real cancel it pushes a channels snapshot so the annotation clears.
func handleChannelTestCancelControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	platform := stringFromPatch(cmd.Patch, "platform")
	if strings.TrimSpace(platform) == "" {
		platform = stringFromPatch(cmd.Patch, "channel")
	}
	if strings.TrimSpace(platform) == "" {
		return controlErrorWithRequest("channel.test.cancel.error", "unknown_channel", "a channel platform is required", nil, requestID)
	}
	if deps.ChannelTester == nil {
		return controlErrorWithRequest("channel.test.cancel.error", "cancel_unavailable", "live channel testing is unavailable here (run it against the running daemon)", nil, requestID)
	}
	cancelled := deps.ChannelTester.CancelTest(platform)
	if cancelled && deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type: "channel.test.cancel.response",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"platform":       platform,
			"cancelled":      cancelled,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
