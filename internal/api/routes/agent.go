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

		outcome, err := pipeline.RunPipeline(runCtx, p, agentMessagePreset(req), input)
		if err != nil {
			writePipelineTurnFailure(w, err)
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
			// Carried on the SUCCESS path too: a turn the framework answered finalizes normally, so
			// without this the marker existed only on the terminal-failure path and a consumer could
			// not tell an honest-limitation notice from a model answer here.
			ContentOrigin: outcome.ContentOrigin,
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// writePipelineTurnFailure renders a failed pipeline turn for the HTTP chat surfaces.
//
// A TerminalFailure is a turn the system could not ANSWER, not a server fault. The pipeline has
// already synthesized the honest explanation the caller is owed and hung it on the error, so it is
// delivered as the turn's answer, marked framework-authored so a consumer can tell it from a model
// answer. Anything else is a genuine fault and keeps its mapped status.
//
// Shared by BOTH chat entry points deliberately. While only AgentMessage presented terminal
// failures, POST /api/sessions/{id}/messages answered the very same guard-exhausted turn with a
// raw 500 -- recorded in the local-chat-host soak (burst-3, 2026-08-12), where sibling turns of
// the identical condition returned a graceful answer. Two entry points to one pipeline owe the
// caller one failure contract; keep it in one place so they cannot drift apart again.
func writePipelineTurnFailure(w http.ResponseWriter, err error) {
	if resp, ok := terminalFailureAgentResponse(err); ok {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	writeError(w, core.HTTPStatusForError(err), err.Error())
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
		Model:         terminal.FinalRoute(),
		ContentOrigin: pipeline.ContentOriginFrameworkFailureNotice,
	}, true
}

// agentMessagePreset picks the pipeline preset for one /api/agent/message request.
func agentMessagePreset(req agentMessageRequest) pipeline.Config {
	if req.DryRun {
		return pipeline.PresetTest()
	}
	return pipeline.PresetAPI()
}
