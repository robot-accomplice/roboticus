package routes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/hostresources/sampler"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
	"kopos/internal/teaming"
	"kopos/internal/version"
)

// A2ATeamingDeps bundles the runtime dependencies for /api/a2a/v1/* routes.
type A2ATeamingDeps struct {
	Store       *db.Store
	Pipeline    pipeline.Runner
	LLM         *llm.Service
	Config      func() *core.Config
	Jobs        *teaming.JobManager
	EmitA2A     func(peerHandle, capability, outcome string)
}

type peerContextKey struct{}

func peerFromContext(ctx context.Context) (core.A2APeerConfig, bool) {
	p, ok := ctx.Value(peerContextKey{}).(core.A2APeerConfig)
	return p, ok
}

// A2APeerAuth authenticates incoming /api/a2a/v1/* calls against the hot-reloaded
// a2a.peers configuration using constant-time bearer token comparison.
func A2APeerAuth(deps A2ATeamingDeps) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cfg := deps.currentConfig()
			if cfg == nil || !cfg.A2A.Enabled || len(cfg.A2A.Peers) == 0 {
				writeError(w, http.StatusServiceUnavailable, "a2a peer teaming is not enabled")
				return
			}
			auth := strings.TrimSpace(r.Header.Get("Authorization"))
			token := ""
			if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
				token = strings.TrimSpace(auth[7:])
			}
			handle := strings.TrimSpace(r.Header.Get(teaming.HeaderPeerHandle))
			peer, ok := teaming.AuthenticatePeer(cfg.A2A.Peers, token, handle)
			if !ok {
				deps.recordReceipt(r.Context(), fallbackHandle(handle), "auth", "deny", "invalid peer bearer token", nil, "denied")
				writeError(w, http.StatusUnauthorized, "unauthorized peer")
				return
			}
			ctx := context.WithValue(r.Context(), peerContextKey{}, peer)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func fallbackHandle(h string) string {
	if strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	return "unknown"
}

func (d A2ATeamingDeps) currentConfig() *core.Config {
	if d.Config == nil {
		return nil
	}
	return d.Config()
}

func (d A2ATeamingDeps) recordReceipt(ctx context.Context, peerHandle, capability, decision, reason string, payload []byte, outcome string) {
	if d.Store != nil {
		repo := db.NewPeerReceiptRepository(d.Store)
		_, _ = repo.Record(ctx, db.PeerInteractionReceipt{
			PeerHandle:           peerHandle,
			AgentCardFingerprint: "peer:" + peerHandle,
			Capability:           capability,
			GateDecision:         decision,
			GateReason:           reason,
			MessageDigest:        db.ComputeMessageDigest(payload),
			Outcome:              outcome,
			DecidedBy:            "a2a_v1_router",
		})
	}
	if d.EmitA2A != nil {
		d.EmitA2A(peerHandle, capability, outcome)
	}
}

func requirePeerCapability(w http.ResponseWriter, r *http.Request, deps A2ATeamingDeps, capName string, payload []byte) (core.A2APeerConfig, bool) {
	peer, ok := peerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized peer")
		return core.A2APeerConfig{}, false
	}
	if !teaming.PeerAllowsCapability(peer, capName) {
		deps.recordReceipt(r.Context(), peer.Name, capName, "deny", "capability not granted to peer", payload, "denied")
		writeError(w, http.StatusForbidden, fmt.Sprintf("peer %q is not authorized for capability %q", peer.Name, capName))
		return core.A2APeerConfig{}, false
	}
	return peer, true
}

// A2APeerStatus handles GET /api/a2a/v1/status.
func A2APeerStatus(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapStatus, nil)
		if !ok {
			return
		}
		cfg := deps.currentConfig()
		agentName := "Kopos"
		primaryModel := ""
		if cfg != nil {
			if strings.TrimSpace(cfg.Agent.Name) != "" {
				agentName = cfg.Agent.Name
			}
			primaryModel = cfg.Models.Primary
		}
		runningTurns := 0
		if deps.Store != nil {
			_ = deps.Store.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM turns WHERE status = 'running'`).Scan(&runningTurns)
		}
		snap := sampler.Sample(r.Context())
		status := teaming.PeerStatus{
			PeerName:          peer.Name,
			AgentName:         agentName,
			Version:           version.Version,
			PrimaryModel:      primaryModel,
			RunningTurns:      runningTurns,
			CanServe:          deps.Pipeline != nil,
			Capabilities:      teaming.EffectiveCapabilities(peer),
			AuthorityGranted:  teaming.EffectivePeerAuthorityName(peer),
			MemoryAvailableGB: float64(snap.MemoryAvailableBytes) / float64(1<<30),
			Load1:             snap.Load1,
			CheckedAt:         time.Now().UTC().Format(time.RFC3339),
		}
		deps.recordReceipt(r.Context(), peer.Name, teaming.CapStatus, "allow", "", nil, "completed")
		writeJSON(w, http.StatusOK, status)
	}
}

// A2APeerDelegate handles POST /api/a2a/v1/delegate.
func A2APeerDelegate(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := readBoundedBody(r, deps.maxMessageBytes())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapDelegate, body)
		if !ok {
			return
		}
		if deps.Pipeline == nil || deps.Jobs == nil {
			writeError(w, http.StatusServiceUnavailable, "pipeline not configured")
			return
		}
		var req teaming.DelegateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		prompt := strings.TrimSpace(req.Prompt)
		if prompt == "" {
			writeError(w, http.StatusBadRequest, "prompt is required")
			return
		}
		if ctxNote := strings.TrimSpace(req.Context); ctxNote != "" {
			prompt = fmt.Sprintf("[Delegated by peer %q]\nContext:\n%s\n\nTask:\n%s", peer.Name, ctxNote, prompt)
		} else {
			prompt = fmt.Sprintf("[Delegated by peer %q]\n%s", peer.Name, prompt)
		}

		cfg := deps.currentConfig()
		agentName := "Kopos"
		agentID := "default"
		if cfg != nil {
			if strings.TrimSpace(cfg.Agent.Name) != "" {
				agentName = cfg.Agent.Name
			}
			if strings.TrimSpace(cfg.Agent.ID) != "" {
				agentID = cfg.Agent.ID
			}
		}

		job := deps.Jobs.Create(peer.Name, strings.TrimSpace(req.SessionID))
		deps.recordReceipt(r.Context(), peer.Name, teaming.CapDelegate, "allow", "authority="+teaming.EffectivePeerAuthorityName(peer), body, "queued")

		authority := teaming.EffectivePeerAuthority(peer)
		go func(jobID, sessionID, text string) {
			deps.Jobs.MarkRunning(jobID)
			runCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			outcome, runErr := pipeline.RunPipeline(runCtx, deps.Pipeline, pipeline.PresetA2APeer(authority), pipeline.Input{
				Content:   text,
				SessionID: sessionID,
				AgentID:   agentID,
				AgentName: agentName,
				Platform:  "a2a",
				SenderID:  peer.Name,
			})
			if runErr != nil {
				deps.Jobs.Fail(jobID, runErr.Error())
				deps.recordReceipt(context.Background(), peer.Name, teaming.CapDelegate, "allow", runErr.Error(), body, "failed")
				return
			}
			outContent := ""
			outModel := ""
			outSession := sessionID
			if outcome != nil {
				outContent = outcome.Content
				outModel = outcome.Model
				if outcome.SessionID != "" {
					outSession = outcome.SessionID
				}
			}
			deps.Jobs.Complete(jobID, outSession, outContent, outModel)
			deps.recordReceipt(context.Background(), peer.Name, teaming.CapDelegate, "allow", "", body, "completed")
		}(job.JobID, job.SessionID, prompt)

		writeJSON(w, http.StatusAccepted, job)
	}
}

// A2APeerDelegateStatus handles GET /api/a2a/v1/delegate/{id}.
func A2APeerDelegateStatus(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapDelegate, nil)
		if !ok {
			return
		}
		if deps.Jobs == nil {
			writeError(w, http.StatusServiceUnavailable, "job manager not configured")
			return
		}
		jobID := strings.TrimSpace(chi.URLParam(r, "id"))
		job, found := deps.Jobs.Get(jobID, peer.Name)
		if !found {
			writeError(w, http.StatusNotFound, "delegated job not found")
			return
		}
		writeJSON(w, http.StatusOK, job)
	}
}

// A2APeerMemoryQuery handles POST /api/a2a/v1/memory/query.
func A2APeerMemoryQuery(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := readBoundedBody(r, deps.maxMessageBytes())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapMemoryQuery, body)
		if !ok {
			return
		}
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "store not configured")
			return
		}
		var req teaming.MemoryQueryRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if strings.TrimSpace(req.Query) == "" {
			writeError(w, http.StatusBadRequest, "query is required")
			return
		}
		items, err := teaming.QueryPeerMemory(r.Context(), deps.Store, req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		agentName := "Kopos"
		if cfg := deps.currentConfig(); cfg != nil && strings.TrimSpace(cfg.Agent.Name) != "" {
			agentName = cfg.Agent.Name
		}
		deps.recordReceipt(r.Context(), peer.Name, teaming.CapMemoryQuery, "allow", "", body, "completed")
		writeJSON(w, http.StatusOK, teaming.MemoryQueryResponse{PeerName: agentName, Items: items})
	}
}

// A2APeerMemoryShare handles POST /api/a2a/v1/memory/share.
func A2APeerMemoryShare(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := readBoundedBody(r, deps.maxMessageBytes())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapMemoryShare, body)
		if !ok {
			return
		}
		if deps.Store == nil {
			writeError(w, http.StatusServiceUnavailable, "store not configured")
			return
		}
		var req teaming.MemoryShareRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if strings.TrimSpace(req.Key) == "" || strings.TrimSpace(req.Content) == "" {
			writeError(w, http.StatusBadRequest, "key and content are required")
			return
		}
		resp, err := teaming.StorePeerMemory(r.Context(), deps.Store, peer.Name, req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store shared memory")
			return
		}
		deps.recordReceipt(r.Context(), peer.Name, teaming.CapMemoryShare, "allow", "", body, "completed")
		writeJSON(w, http.StatusOK, resp)
	}
}

// A2APeerArtifactTransfer handles POST /api/a2a/v1/artifacts.
func A2APeerArtifactTransfer(deps A2ATeamingDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		maxBytes := deps.maxArtifactBytes()
		// Account for base64 expansion (~4/3) plus JSON envelope overhead.
		body, err := readBoundedBody(r, int64(maxBytes)*2+4096)
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		peer, ok := requirePeerCapability(w, r, deps, teaming.CapArtifactTransfer, body)
		if !ok {
			return
		}
		var req teaming.ArtifactTransferRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		ws := ""
		if cfg := deps.currentConfig(); cfg != nil {
			ws = strings.TrimSpace(cfg.Agent.Workspace)
		}
		resp, err := teaming.SavePeerArtifact(ws, peer.Name, req, maxBytes)
		if err != nil {
			switch {
			case errors.Is(err, teaming.ErrInvalidPath), errors.Is(err, teaming.ErrInvalidBase64), errors.Is(err, teaming.ErrChecksumMismatch):
				deps.recordReceipt(r.Context(), peer.Name, teaming.CapArtifactTransfer, "deny", err.Error(), body, "denied")
				writeError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, teaming.ErrArtifactTooBig):
				writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			case errors.Is(err, teaming.ErrNoWorkspace):
				writeError(w, http.StatusServiceUnavailable, err.Error())
			default:
				writeError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		deps.recordReceipt(r.Context(), peer.Name, teaming.CapArtifactTransfer, "allow", resp.SavedPath, body, "completed")
		writeJSON(w, http.StatusOK, resp)
	}
}

func (d A2ATeamingDeps) maxMessageBytes() int64 {
	if cfg := d.currentConfig(); cfg != nil && cfg.A2A.MaxMessageSize > 0 {
		return int64(cfg.A2A.MaxMessageSize)
	}
	return 65536
}

func (d A2ATeamingDeps) maxArtifactBytes() int {
	if cfg := d.currentConfig(); cfg != nil && cfg.A2A.MaxArtifactBytes > 0 {
		return cfg.A2A.MaxArtifactBytes
	}
	return 10 << 20
}

func readBoundedBody(r *http.Request, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = 65536
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("payload exceeds limit of %d bytes", limit)
	}
	return data, nil
}
