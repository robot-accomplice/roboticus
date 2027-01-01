package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/camera"
	"roboticus/internal/llm"
)

// StartVisualWatchTool starts a consent-gated local camera watch (for example,
// "tell me when someone enters the room" or "focus mode: alert if I pick up my phone").
type StartVisualWatchTool struct {
	mgr      *camera.VisualWatchManager
	onNotify func(sessionID, channel, recipient, watchID, note string)
}

func NewStartVisualWatchTool(mgr *camera.VisualWatchManager, onNotify func(sessionID, channel, recipient, watchID, note string)) *StartVisualWatchTool {
	return &StartVisualWatchTool{mgr: mgr, onNotify: onNotify}
}

func (t *StartVisualWatchTool) Name() string { return "start_visual_watch" }
func (t *StartVisualWatchTool) Description() string {
	return "Start a bounded, consent-gated local camera watch that monitors for a specific visual condition (such as someone entering the room or phone use during a focus session) and notifies the user when matched."
}
func (t *StartVisualWatchTool) Risk() RiskLevel { return RiskDangerous }
func (t *StartVisualWatchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"condition":{"type":"string","description":"Visual condition to watch for"},"interval_seconds":{"type":"integer","description":"Seconds between frame checks (0 uses default)"},"duration_minutes":{"type":"integer","description":"Max minutes to watch before auto-stopping (0 uses default)"},"one_shot":{"type":"boolean","description":"Stop automatically after the first match","default":true}},"required":["condition"]}`)
}

func (t *StartVisualWatchTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if t.mgr == nil {
		return nil, fmt.Errorf("visual watch is unavailable: no watch manager configured")
	}
	var args struct {
		Condition       string `json:"condition"`
		IntervalSeconds int    `json:"interval_seconds"`
		DurationMinutes int    `json:"duration_minutes"`
		OneShot         *bool  `json:"one_shot"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	oneShot := true
	if args.OneShot != nil {
		oneShot = *args.OneShot
	}
	consent := llm.ConsentUnknown
	if tctx != nil && tctx.ConsentConfirmed {
		consent = llm.ConsentGranted
	}
	spec := camera.WatchSpec{
		Condition:   strings.TrimSpace(args.Condition),
		Interval:    time.Duration(max(args.IntervalSeconds, 0)) * time.Second,
		MaxDuration: time.Duration(max(args.DurationMinutes, 0)) * time.Minute,
		OneShot:     oneShot,
		Capture: camera.CaptureRequest{
			Consent: consent,
			Purpose: "visual_watch: " + strings.TrimSpace(args.Condition),
		},
	}
	if tctx != nil {
		sid, ch, recip := tctx.SessionID, tctx.Channel, tctx.RecipientID
		spec.Capture.Channel = ch
		spec.Capture.RequestedBy = firstNonEmpty(tctx.AgentID, tctx.AgentName)
		if t.onNotify != nil {
			spec.OnMatch = func(watchID, note string) {
				t.onNotify(sid, ch, recip, watchID, note)
			}
		}
	}
	info, err := t.mgr.Start(context.Background(), spec)
	if err != nil {
		return nil, err
	}
	return &Result{
		Output: fmt.Sprintf("Started visual watch %s for %q (expires %s, one_shot=%v).",
			info.ID, info.Condition, info.ExpiresAt.UTC().Format(time.RFC3339), info.OneShot),
		Source: "builtin",
	}, nil
}

// StopVisualWatchTool stops an active visual watch by ID.
type StopVisualWatchTool struct {
	mgr *camera.VisualWatchManager
}

func NewStopVisualWatchTool(mgr *camera.VisualWatchManager) *StopVisualWatchTool {
	return &StopVisualWatchTool{mgr: mgr}
}

func (t *StopVisualWatchTool) Name() string { return "stop_visual_watch" }
func (t *StopVisualWatchTool) Description() string {
	return "Stop an active visual camera watch by its watch_id."
}
func (t *StopVisualWatchTool) Risk() RiskLevel { return RiskSafe }
func (t *StopVisualWatchTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"watch_id":{"type":"string","description":"The watch ID returned by start_visual_watch"}},"required":["watch_id"]}`)
}

func (t *StopVisualWatchTool) Execute(_ context.Context, params string, _ *Context) (*Result, error) {
	if t.mgr == nil {
		return nil, fmt.Errorf("visual watch is unavailable: no watch manager configured")
	}
	var args struct {
		WatchID string `json:"watch_id"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if t.mgr.Stop(args.WatchID) {
		return &Result{Output: fmt.Sprintf("Stopped visual watch %s.", strings.TrimSpace(args.WatchID)), Source: "builtin"}, nil
	}
	return &Result{Output: fmt.Sprintf("No active visual watch found with id %q.", strings.TrimSpace(args.WatchID)), Source: "builtin"}, nil
}
