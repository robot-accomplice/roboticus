package teaming

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Client sends authenticated A2A v1 requests to configured peer Roboticus instances
// and records auditable peer_interaction_receipts.
type Client struct {
	SelfName string
	Store    *db.Store
	HTTP     *http.Client
}

// Status queries GET /api/a2a/v1/status on peer.
func (c *Client) Status(ctx context.Context, peer core.A2APeerConfig, defaultTimeout time.Duration) (PeerStatus, error) {
	var out PeerStatus
	err := c.doJSON(ctx, peer, CapStatus, http.MethodGet, "/api/a2a/v1/status", nil, &out, defaultTimeout)
	return out, err
}

// StartDelegate submits an async task to POST /api/a2a/v1/delegate.
func (c *Client) StartDelegate(ctx context.Context, peer core.A2APeerConfig, req DelegateRequest, defaultTimeout time.Duration) (DelegateJob, error) {
	var out DelegateJob
	err := c.doJSON(ctx, peer, CapDelegate, http.MethodPost, "/api/a2a/v1/delegate", req, &out, defaultTimeout)
	return out, err
}

// PollDelegate fetches GET /api/a2a/v1/delegate/{jobID}.
func (c *Client) PollDelegate(ctx context.Context, peer core.A2APeerConfig, jobID string, defaultTimeout time.Duration) (DelegateJob, error) {
	var out DelegateJob
	err := c.doJSON(ctx, peer, CapDelegate, http.MethodGet, "/api/a2a/v1/delegate/"+strings.TrimSpace(jobID), nil, &out, defaultTimeout)
	return out, err
}

// DelegateAndWait submits a task and polls until completion, failure, or maxWait.
func (c *Client) DelegateAndWait(ctx context.Context, peer core.A2APeerConfig, req DelegateRequest, defaultTimeout, pollInterval, maxWait time.Duration) (DelegateJob, error) {
	job, err := c.StartDelegate(ctx, peer, req, defaultTimeout)
	if err != nil {
		return DelegateJob{}, err
	}
	if pollInterval <= 0 {
		pollInterval = 1500 * time.Millisecond
	}
	if maxWait <= 0 {
		maxWait = 5 * time.Minute
	}
	deadline := time.Now().Add(maxWait)
	for job.Status == "queued" || job.Status == "running" {
		if time.Now().After(deadline) {
			return job, nil
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(pollInterval):
		}
		next, pollErr := c.PollDelegate(ctx, peer, job.JobID, defaultTimeout)
		if pollErr != nil {
			return job, pollErr
		}
		job = next
	}
	return job, nil
}

// QueryMemory calls POST /api/a2a/v1/memory/query on peer.
func (c *Client) QueryMemory(ctx context.Context, peer core.A2APeerConfig, req MemoryQueryRequest, defaultTimeout time.Duration) (MemoryQueryResponse, error) {
	var out MemoryQueryResponse
	err := c.doJSON(ctx, peer, CapMemoryQuery, http.MethodPost, "/api/a2a/v1/memory/query", req, &out, defaultTimeout)
	return out, err
}

// ShareMemory calls POST /api/a2a/v1/memory/share on peer.
func (c *Client) ShareMemory(ctx context.Context, peer core.A2APeerConfig, req MemoryShareRequest, defaultTimeout time.Duration) (MemoryShareResponse, error) {
	var out MemoryShareResponse
	err := c.doJSON(ctx, peer, CapMemoryShare, http.MethodPost, "/api/a2a/v1/memory/share", req, &out, defaultTimeout)
	return out, err
}

// TransferArtifact calls POST /api/a2a/v1/artifacts on peer with raw file bytes.
func (c *Client) TransferArtifact(ctx context.Context, peer core.A2APeerConfig, relPath string, data []byte, note string, defaultTimeout time.Duration) (ArtifactTransferResponse, error) {
	req := ArtifactTransferRequest{
		RelPath:       relPath,
		ContentBase64: base64.StdEncoding.EncodeToString(data),
		SHA256:        db.ComputeMessageDigest(data),
		Note:          note,
	}
	var out ArtifactTransferResponse
	err := c.doJSON(ctx, peer, CapArtifactTransfer, http.MethodPost, "/api/a2a/v1/artifacts", req, &out, defaultTimeout)
	return out, err
}

func (c *Client) doJSON(ctx context.Context, peer core.A2APeerConfig, capName, method, path string, body any, out any, defaultTimeout time.Duration) error {
	baseURL := strings.TrimRight(strings.TrimSpace(peer.URL), "/")
	if baseURL == "" {
		return fmt.Errorf("peer %q has no URL configured", peer.Name)
	}
	token := ResolvePeerToken(peer.Token)
	if token == "" {
		return fmt.Errorf("peer %q has no token configured", peer.Name)
	}
	var payload []byte
	var reqBody io.Reader
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reqBody = bytes.NewReader(payload)
	}
	timeout := defaultTimeout
	if peer.TimeoutSeconds > 0 {
		timeout = time.Duration(peer.TimeoutSeconds) * time.Second
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, baseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if c.SelfName != "" {
		req.Header.Set(HeaderPeerHandle, c.SelfName)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		c.recordOutboundReceipt(ctx, peer.Name, capName, payload, nil, "error", err.Error())
		return fmt.Errorf("peer %q (%s %s): %w", peer.Name, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		c.recordOutboundReceipt(ctx, peer.Name, capName, payload, nil, "error", err.Error())
		return fmt.Errorf("read peer %q response: %w", peer.Name, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.recordOutboundReceipt(ctx, peer.Name, capName, payload, respBytes, "denied", fmt.Sprintf("http %d", resp.StatusCode))
		return fmt.Errorf("peer %q returned HTTP %d: %s", peer.Name, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode peer %q response: %w", peer.Name, err)
		}
	}
	c.recordOutboundReceipt(ctx, peer.Name, capName, payload, respBytes, "completed", "")
	return nil
}

// AuditPayloadString formats an A2A payload for transparent storage in peer_interaction_receipts.
// Artifact transfers replace raw base64 binary blobs with metadata (rel_path, sha256, note, base64_len)
// while keeping all text/JSON messages verbatim.
func AuditPayloadString(capability string, raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if strings.HasSuffix(capability, CapArtifactTransfer) {
		var art ArtifactTransferRequest
		if json.Unmarshal(raw, &art) == nil && art.ContentBase64 != "" {
			summary, _ := json.Marshal(map[string]any{
				"rel_path":   art.RelPath,
				"sha256":     art.SHA256,
				"note":       art.Note,
				"base64_len": len(art.ContentBase64),
			})
			return string(summary)
		}
	}
	return string(raw)
}

func (c *Client) recordOutboundReceipt(ctx context.Context, peerHandle, capability string, reqPayload, respPayload []byte, outcome, reason string) {
	if c.Store == nil {
		return
	}
	repo := db.NewPeerReceiptRepository(c.Store)
	_, _ = repo.Record(ctx, db.PeerInteractionReceipt{
		PeerHandle:           peerHandle,
		AgentCardFingerprint: "outbound:" + peerHandle,
		Capability:           "outbound:" + capability,
		GateDecision:         "allow",
		GateReason:           reason,
		MessageDigest:        db.ComputeMessageDigest(reqPayload),
		Direction:            "outbound",
		RequestPayload:       AuditPayloadString(capability, reqPayload),
		ResponsePayload:      string(respPayload),
		Outcome:              outcome,
		DecidedBy:            "teaming_client",
	})
}
