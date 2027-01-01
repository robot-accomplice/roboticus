package routes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

// AgentMessageStream handles SSE streaming inference requests.
// The pipeline prepares full context and this route owns only SSE framing.
func AgentMessageStream(p pipeline.Runner, llmSvc *llm.Service, agentName string, finalizer ...pipeline.StreamFinalizer) http.HandlerFunc {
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

		input := pipeline.Input{
			Content:      req.Content,
			ContentParts: req.ContentParts,
			SessionID:    req.SessionID,
			TurnID:       req.TurnID,
			AgentID:      req.AgentID,
			AgentName:    agentName,
			Platform:     "api",
			NoEscalate:   req.NoEscalate,
		}

		outcome, err := pipeline.RunPipeline(r.Context(), p, pipeline.PresetStreaming(), input)
		if err != nil {
			writeError(w, core.HTTPStatusForError(err), err.Error())
			return
		}
		if !outcome.Stream {
			writeJSON(w, http.StatusOK, outcome)
			return
		}

		streamReq := outcome.StreamRequest
		if streamReq == nil {
			log.Warn().Msg("SSE streaming without StreamPreparer; context will be incomplete")
			streamReq = &llm.Request{Messages: []llm.Message{{Role: "user", Content: req.Content, ContentParts: req.ContentParts}}}
		}
		streamReq.Stream = true

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, "streaming not supported")
			return
		}

		var fin pipeline.StreamFinalizer
		if len(finalizer) > 0 {
			fin = finalizer[0]
		}
		streamAgentSSE(w, flusher, r, llmSvc, outcome, streamReq, fin)
	}
}

func streamAgentSSE(
	w http.ResponseWriter,
	flusher http.Flusher,
	r *http.Request,
	llmSvc *llm.Service,
	outcome *pipeline.Outcome,
	streamReq *llm.Request,
	fin pipeline.StreamFinalizer,
) {
	chunks, errs := llmSvc.Stream(outcome.StreamContext(r.Context()), streamReq)
	outcome.Model = streamReq.Model
	_ = writeSSEPayload(w, flusher, map[string]any{
		"type": "stream_start", "session_id": outcome.SessionID, "turn_id": outcome.TurnID, "model": outcome.Model,
	})

	var fullContent strings.Builder
	for chunk := range chunks {
		fullContent.WriteString(chunk.Delta)
	}

	if streamErr := drainStreamError(errs); streamErr != nil {
		if fin != nil {
			fin.FailStream(r.Context(), outcome, streamErr)
		}
		_ = writeSSEPayload(w, flusher, map[string]any{"type": "error", "error": streamErr.Error()})
		return
	}

	finalContent := fullContent.String()
	if fin != nil {
		if err := fin.FinalizeStream(r.Context(), outcome, finalContent); err != nil {
			_ = writeSSEPayload(w, flusher, map[string]any{
				"type":       "error",
				"session_id": outcome.SessionID,
				"turn_id":    outcome.TurnID,
				"error":      pipeline.UserVisibleFailureMessage(err),
			})
			return
		}
		finalContent = outcome.Content
	}
	for _, delta := range streamDeltas(finalContent) {
		if err := writeSSEPayload(w, flusher, map[string]any{
			"type": "chunk", "delta": delta,
		}); err != nil {
			log.Trace().Err(err).Msg("stream: SSE chunk write failed")
			return
		}
	}

	if err := writeSSEPayload(w, flusher, map[string]any{
		"type":       "stream_end",
		"session_id": outcome.SessionID,
		"turn_id":    outcome.TurnID,
		"model":      outcome.Model,
		"tokens_in":  outcome.TokensIn,
		"tokens_out": outcome.TokensOut,
	}); err != nil {
		log.Trace().Err(err).Msg("stream: SSE done write failed")
	}
}

func drainStreamError(errs <-chan error) error {
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}

func streamDeltas(content string) []string {
	if content == "" {
		return nil
	}
	return []string{content}
}

func writeSSEPayload(w http.ResponseWriter, flusher http.Flusher, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
