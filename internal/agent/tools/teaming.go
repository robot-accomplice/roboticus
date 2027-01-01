package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/teaming"
)

// TeamingRuntime supplies hot-reloaded A2A peer configuration and the outbound teaming client.
type TeamingRuntime struct {
	Config func() core.A2AConfig
	Client *teaming.Client
}

func (r *TeamingRuntime) resolvePeer(name string) (core.A2APeerConfig, core.A2AConfig, error) {
	if r == nil || r.Config == nil || r.Client == nil {
		return core.A2APeerConfig{}, core.A2AConfig{}, fmt.Errorf("multi-instance teaming is not configured")
	}
	cfg := r.Config()
	if !cfg.Enabled || len(cfg.Peers) == 0 {
		return core.A2APeerConfig{}, cfg, fmt.Errorf("no A2A peers are configured in [a2a.peers]")
	}
	peer, ok := teaming.FindPeer(cfg.Peers, name)
	if !ok {
		names := make([]string, 0, len(cfg.Peers))
		for _, p := range cfg.Peers {
			names = append(names, p.Name)
		}
		return core.A2APeerConfig{}, cfg, fmt.Errorf("unknown peer %q: configured peers are %s", name, strings.Join(names, ", "))
	}
	return peer, cfg, nil
}

func defaultPeerTimeout(cfg core.A2AConfig) time.Duration {
	if cfg.RequestTimeoutSeconds > 0 {
		return time.Duration(cfg.RequestTimeoutSeconds) * time.Second
	}
	return 30 * time.Second
}

// --- ListPeersTool ---

// ListPeersTool lists configured Roboticus peer instances and optionally probes their live status.
type ListPeersTool struct {
	Runtime *TeamingRuntime
}

func (t *ListPeersTool) Name() string       { return "list_peers" }
func (t *ListPeersTool) Risk() RiskLevel    { return RiskSafe }
func (t *ListPeersTool) ParallelSafe() bool { return true }
func (t *ListPeersTool) Description() string {
	return "List configured Roboticus peer instances for multi-instance teaming and optionally probe their live health, model, and running-turn load."
}
func (t *ListPeersTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"probe": {"type": "boolean", "description": "When true (default), query each peer's /api/a2a/v1/status endpoint for live health and load."}
		}
	}`)
}

func (t *ListPeersTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	p := struct {
		Probe *bool `json:"probe"`
	}{}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &p); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	probe := p.Probe == nil || *p.Probe
	if t.Runtime == nil || t.Runtime.Config == nil {
		return &Result{Output: "No A2A peers configured."}, nil
	}
	cfg := t.Runtime.Config()
	if len(cfg.Peers) == 0 {
		return &Result{Output: "No A2A peers configured."}, nil
	}
	timeout := defaultPeerTimeout(cfg)
	type peerSummary struct {
		Name         string              `json:"name"`
		URL          string              `json:"url"`
		Capabilities []string            `json:"capabilities"`
		Authority    string              `json:"authority_ceiling"`
		Status       *teaming.PeerStatus `json:"status,omitempty"`
		Error        string              `json:"error,omitempty"`
	}
	out := make([]peerSummary, 0, len(cfg.Peers))
	for _, peer := range cfg.Peers {
		entry := peerSummary{
			Name:         peer.Name,
			URL:          peer.URL,
			Capabilities: teaming.EffectiveCapabilities(peer),
			Authority:    teaming.EffectivePeerAuthorityName(peer),
		}
		if probe && t.Runtime.Client != nil {
			st, err := t.Runtime.Client.Status(ctx, peer, timeout)
			if err != nil {
				entry.Error = err.Error()
			} else {
				entry.Status = &st
			}
		}
		out = append(out, entry)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	return &Result{Output: string(raw)}, nil
}

// --- DelegateToPeerTool ---

// DelegateToPeerTool delegates a task to a peer Roboticus instance or polls an existing job.
type DelegateToPeerTool struct {
	Runtime *TeamingRuntime
}

func (t *DelegateToPeerTool) Name() string    { return "delegate_to_peer" }
func (t *DelegateToPeerTool) Risk() RiskLevel { return RiskCaution }
func (t *DelegateToPeerTool) Description() string {
	return "Delegate a task to a configured peer Roboticus instance (e.g. arrakis or mac) over A2A. Supports async job submission, waiting for completion, or polling an existing job_id."
}
func (t *DelegateToPeerTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"peer": {"type": "string", "description": "Peer name from list_peers (e.g. arrakis, mac)"},
			"prompt": {"type": "string", "description": "Task or question to delegate (required unless polling job_id)"},
			"context": {"type": "string", "description": "Optional concise background context for the peer"},
			"session_id": {"type": "string", "description": "Optional peer session_id to continue an earlier collaboration"},
			"job_id": {"type": "string", "description": "Existing job_id to poll instead of starting a new delegation"},
			"wait": {"type": "boolean", "description": "Wait for completion (default true); set false to return job_id immediately"}
		},
		"required": ["peer"]
	}`)
}

func (t *DelegateToPeerTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		Peer      string `json:"peer"`
		Prompt    string `json:"prompt"`
		Context   string `json:"context"`
		SessionID string `json:"session_id"`
		JobID     string `json:"job_id"`
		Wait      *bool  `json:"wait"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	peer, cfg, err := t.Runtime.resolvePeer(p.Peer)
	if err != nil {
		return nil, err
	}
	timeout := defaultPeerTimeout(cfg)
	if jobID := strings.TrimSpace(p.JobID); jobID != "" {
		job, err := t.Runtime.Client.PollDelegate(ctx, peer, jobID, timeout)
		if err != nil {
			return nil, err
		}
		raw, _ := json.MarshalIndent(job, "", "  ")
		return &Result{Output: string(raw)}, nil
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required when job_id is omitted")
	}
	req := teaming.DelegateRequest{
		Prompt:    p.Prompt,
		Context:   p.Context,
		SessionID: p.SessionID,
	}
	wait := p.Wait == nil || *p.Wait
	var job teaming.DelegateJob
	if wait {
		pollInterval := time.Duration(cfg.DelegatePollIntervalMs) * time.Millisecond
		maxWait := time.Duration(cfg.DelegateMaxWaitSeconds) * time.Second
		job, err = t.Runtime.Client.DelegateAndWait(ctx, peer, req, timeout, pollInterval, maxWait)
	} else {
		job, err = t.Runtime.Client.StartDelegate(ctx, peer, req, timeout)
	}
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(job, "", "  ")
	return &Result{Output: string(raw)}, nil
}

// --- QueryPeerMemoryTool ---

// QueryPeerMemoryTool searches a peer Roboticus instance's semantic memory and shared knowledge.
type QueryPeerMemoryTool struct {
	Runtime *TeamingRuntime
}

func (t *QueryPeerMemoryTool) Name() string       { return "query_peer_memory" }
func (t *QueryPeerMemoryTool) Risk() RiskLevel    { return RiskSafe }
func (t *QueryPeerMemoryTool) ParallelSafe() bool { return true }
func (t *QueryPeerMemoryTool) Description() string {
	return "Search a configured peer Roboticus instance's semantic memory and shared knowledge."
}
func (t *QueryPeerMemoryTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"peer": {"type": "string", "description": "Peer name from list_peers"},
			"query": {"type": "string", "description": "Search term or phrase"},
			"category": {"type": "string", "description": "Optional memory category filter"},
			"limit": {"type": "integer", "description": "Max items to return (default 20, max 50)"}
		},
		"required": ["peer", "query"]
	}`)
}

func (t *QueryPeerMemoryTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		Peer     string `json:"peer"`
		Query    string `json:"query"`
		Category string `json:"category"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	peer, cfg, err := t.Runtime.resolvePeer(p.Peer)
	if err != nil {
		return nil, err
	}
	resp, err := t.Runtime.Client.QueryMemory(ctx, peer, teaming.MemoryQueryRequest{
		Query:    p.Query,
		Category: p.Category,
		Limit:    p.Limit,
	}, defaultPeerTimeout(cfg))
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(resp, "", "  ")
	return &Result{Output: string(raw)}, nil
}

// --- ShareWithPeerTool ---

// ShareWithPeerTool pushes a durable fact, decision, or knowledge snippet to a peer's semantic memory.
type ShareWithPeerTool struct {
	Runtime *TeamingRuntime
}

func (t *ShareWithPeerTool) Name() string    { return "share_with_peer" }
func (t *ShareWithPeerTool) Risk() RiskLevel { return RiskCaution }
func (t *ShareWithPeerTool) Description() string {
	return "Share a durable fact, decision, or knowledge entry into a peer Roboticus instance's semantic memory."
}
func (t *ShareWithPeerTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"peer": {"type": "string", "description": "Peer name from list_peers"},
			"key": {"type": "string", "description": "Short unique key for this knowledge item"},
			"content": {"type": "string", "description": "The fact, decision, or knowledge content to share"},
			"category": {"type": "string", "description": "Optional category (default peer_shared)"},
			"confidence": {"type": "number", "description": "Optional confidence 0..1 (default 0.85)"}
		},
		"required": ["peer", "key", "content"]
	}`)
}

func (t *ShareWithPeerTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		Peer       string  `json:"peer"`
		Key        string  `json:"key"`
		Content    string  `json:"content"`
		Category   string  `json:"category"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	peer, cfg, err := t.Runtime.resolvePeer(p.Peer)
	if err != nil {
		return nil, err
	}
	resp, err := t.Runtime.Client.ShareMemory(ctx, peer, teaming.MemoryShareRequest{
		Category:   p.Category,
		Key:        p.Key,
		Content:    p.Content,
		Confidence: p.Confidence,
	}, defaultPeerTimeout(cfg))
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(resp, "", "  ")
	return &Result{Output: string(raw)}, nil
}

// --- TransferPeerArtifactTool ---

// TransferPeerArtifactTool sends a workspace file to a peer's peer-artifacts/<self>/ directory.
type TransferPeerArtifactTool struct {
	Runtime *TeamingRuntime
}

func (t *TransferPeerArtifactTool) Name() string    { return "transfer_peer_artifact" }
func (t *TransferPeerArtifactTool) Risk() RiskLevel { return RiskCaution }
func (t *TransferPeerArtifactTool) Description() string {
	return "Transfer a file from your workspace to a peer Roboticus instance's peer-artifacts directory."
}
func (t *TransferPeerArtifactTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"peer": {"type": "string", "description": "Peer name from list_peers"},
			"local_path": {"type": "string", "description": "Relative path inside your workspace to send"},
			"remote_rel_path": {"type": "string", "description": "Optional destination relative path under peer-artifacts/<self>/ (defaults to local_path)"},
			"note": {"type": "string", "description": "Optional note describing the artifact"}
		},
		"required": ["peer", "local_path"]
	}`)
}

func (t *TransferPeerArtifactTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Peer          string `json:"peer"`
		LocalPath     string `json:"local_path"`
		RemoteRelPath string `json:"remote_rel_path"`
		Note          string `json:"note"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	peer, cfg, err := t.Runtime.resolvePeer(p.Peer)
	if err != nil {
		return nil, err
	}
	cleanLocal, ok := teaming.SanitizeArtifactRelPath(p.LocalPath)
	if !ok {
		return nil, fmt.Errorf("local_path must be a clean relative path inside the workspace")
	}
	ws := ""
	if tctx != nil {
		ws = strings.TrimSpace(tctx.Workspace)
	}
	if ws == "" {
		return nil, fmt.Errorf("workspace is not configured")
	}
	fullPath := filepath.Join(ws, filepath.FromSlash(cleanLocal))
	if !strings.HasPrefix(filepath.Clean(fullPath), filepath.Clean(ws)+string(filepath.Separator)) {
		return nil, fmt.Errorf("local_path escapes workspace")
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, fmt.Errorf("read local artifact %q: %w", cleanLocal, err)
	}
	maxBytes := cfg.MaxArtifactBytes
	if maxBytes <= 0 {
		maxBytes = 10 << 20
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("artifact size %d exceeds max_artifact_bytes (%d)", len(data), maxBytes)
	}
	remoteRel := strings.TrimSpace(p.RemoteRelPath)
	if remoteRel == "" {
		remoteRel = cleanLocal
	}
	resp, err := t.Runtime.Client.TransferArtifact(ctx, peer, remoteRel, data, p.Note, defaultPeerTimeout(cfg))
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(resp, "", "  ")
	return &Result{Output: string(raw)}, nil
}
