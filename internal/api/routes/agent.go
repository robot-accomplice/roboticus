package routes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
)

// EventPublisher is an interface for publishing events (avoids import cycle with api package).
type EventPublisher interface {
	PublishEvent(eventType string, data any)
}

// AgentMessage handles standard (non-streaming) inference requests.
func AgentMessage(p pipeline.Runner, agentName string, bus ...EventPublisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req agentMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Content == "" && len(req.ContentParts) == 0 {
			writeError(w, http.StatusBadRequest, "content is required")
			return
		}
		if req.AgentID == "" {
			req.AgentID = "default"
		}

		platform := "api"
		if req.Channel != "" {
			platform = req.Channel
		}

		input := pipeline.Input{
			Content:       req.Content,
			ContentParts:  req.ContentParts,
			SessionID:     req.SessionID,
			TurnID:        req.TurnID,
			AgentID:       req.AgentID,
			AgentName:     agentName,
			Platform:      platform,
			SenderID:      req.SenderID,
			ChatID:        req.GroupID,
			ModelOverride: req.Model,
			NoEscalate:    req.NoEscalate,
		}

		runCtx := r.Context()
		if req.ExecutionTimeoutMs > 0 {
			timeout := time.Duration(req.ExecutionTimeoutMs) * time.Millisecond
			if timeout > 0 {
				var cancel context.CancelFunc
				runCtx, cancel = context.WithTimeout(context.Background(), timeout)
				defer cancel()
			}
		}
		if req.ModelCallTimeoutMs > 0 {
			runCtx = core.WithModelCallTimeout(runCtx, time.Duration(req.ModelCallTimeoutMs)*time.Millisecond)
		}

		// r.Context(), NOT runCtx: when ExecutionTimeoutMs is set, runCtx is derived from
		// context.Background() so the turn outlives the HTTP request, which also drops the
		// middleware's authentication tag. Reading the preset from runCtx would grant every
		// keyless caller full authority again, and only when they passed a timeout.
		outcome, err := pipeline.RunPipeline(runCtx, p, APIPresetFor(r.Context()), input)
		if err != nil {
			if resp, ok := terminalFailureAgentResponse(err); ok {
				writeJSON(w, http.StatusOK, resp)
				return
			}
			writeError(w, core.HTTPStatusForError(err), err.Error())
			return
		}

		// Publish to WebSocket event bus if available.
		if len(bus) > 0 && bus[0] != nil {
			payload := map[string]any{
				"session_id": outcome.SessionID,
				"content":    outcome.Content,
				"model":      outcome.Model,
				"tokens_in":  outcome.TokensIn,
				"tokens_out": outcome.TokensOut,
			}
			if outcome.ModelShiftFrom != "" {
				payload["model_shift"] = map[string]any{
					"from":     outcome.ModelShiftFrom,
					"to":       outcome.ModelShiftTo,
					"warning":  outcome.ModelShiftWarning,
					"degraded": outcome.ModelShiftDegraded,
				}
			}
			bus[0].PublishEvent("agent.reply", payload)
		}

		resp := agentMessageResponse{
			SessionID:          outcome.SessionID,
			MessageID:          outcome.MessageID,
			TurnID:             outcome.TurnID,
			Content:            outcome.Content,
			Model:              outcome.Model,
			TokensIn:           outcome.TokensIn,
			TokensOut:          outcome.TokensOut,
			ReactTurns:         outcome.ReactTurns,
			ModelShiftFrom:     outcome.ModelShiftFrom,
			ModelShiftTo:       outcome.ModelShiftTo,
			ModelShiftWarning:  outcome.ModelShiftWarning,
			ModelShiftDegraded: outcome.ModelShiftDegraded,
			AssistantMessageID: outcome.MessageID,
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func terminalFailureAgentResponse(err error) (agentMessageResponse, bool) {
	var terminal *pipeline.TerminalFailure
	if !errors.As(err, &terminal) {
		return agentMessageResponse{}, false
	}
	content := pipeline.UserVisibleFailureMessage(err)
	if content == "" {
		return agentMessageResponse{}, false
	}
	return agentMessageResponse{
		SessionID:     terminal.Summary.SessionID,
		TurnID:        terminal.Summary.TurnID,
		Content:       content,
		Model:         terminal.Summary.FinalModel,
		ContentOrigin: pipeline.ContentOriginFrameworkFailureNotice,
	}, true
}
