package teaming_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/api/routes"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/teaming"
	"roboticus/internal/testutil"
)

type fakePeerPipeline struct {
	reply     string
	gotCfg    pipeline.Config
	gotInput  pipeline.Input
	callCount int
}

func (f *fakePeerPipeline) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	f.gotCfg = cfg
	f.gotInput = input
	f.callCount++
	return &pipeline.Outcome{
		SessionID: "sess-remote-1",
		Content:   f.reply,
		Model:     "llama-cpp/test-model",
	}, nil
}

func newTestTeamingServer(t *testing.T, peers []core.A2APeerConfig, pipe pipeline.Runner) (*httptest.Server, *db.Store, string) {
	t.Helper()
	store := testutil.TempStore(t)
	ws := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Agent.Name = "Roboticus"
	cfg.Agent.Workspace = ws
	cfg.Models.Primary = "llama-cpp/qwen4-test"
	cfg.A2A.Enabled = true
	cfg.A2A.Peers = peers

	deps := routes.A2ATeamingDeps{
		Store:    store,
		Pipeline: pipe,
		Config:   func() *core.Config { return &cfg },
		Jobs:     teaming.NewJobManager(time.Hour),
	}
	r := chi.NewRouter()
	r.Route("/api/a2a/v1", func(r chi.Router) {
		r.Use(routes.A2APeerAuth(deps))
		r.Get("/status", routes.A2APeerStatus(deps))
		r.Post("/delegate", routes.A2APeerDelegate(deps))
		r.Get("/delegate/{id}", routes.A2APeerDelegateStatus(deps))
		r.Post("/memory/query", routes.A2APeerMemoryQuery(deps))
		r.Post("/memory/share", routes.A2APeerMemoryShare(deps))
		r.Post("/artifacts", routes.A2APeerArtifactTransfer(deps))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, store, ws
}

func TestTeaming_AuthAndCapabilityEnforcement(t *testing.T) {
	peers := []core.A2APeerConfig{
		{
			Name:             "mac",
			URL:              "http://unused",
			Token:            "secret-mac-token",
			Capabilities:     []string{teaming.CapStatus},
			AuthorityCeiling: "peer",
		},
	}
	srv, store, _ := newTestTeamingServer(t, peers, &fakePeerPipeline{reply: "ok"})

	// Wrong token is rejected with 401 and recorded in peer_interaction_receipts.
	badClient := &teaming.Client{SelfName: "mac"}
	badPeer := core.A2APeerConfig{Name: "arrakis", URL: srv.URL, Token: "wrong-token"}
	if _, err := badClient.Status(context.Background(), badPeer, 5*time.Second); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 for wrong token, got %v", err)
	}

	// Valid token succeeds for allowed capability (status) and is forbidden for disallowed capability (delegate).
	goodPeer := core.A2APeerConfig{Name: "arrakis", URL: srv.URL, Token: "secret-mac-token"}
	st, err := badClient.Status(context.Background(), goodPeer, 5*time.Second)
	if err != nil {
		t.Fatalf("status with valid token failed: %v", err)
	}
	if st.AgentName != "Roboticus" || st.AuthorityGranted != "peer" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if _, err := badClient.StartDelegate(context.Background(), goodPeer, teaming.DelegateRequest{Prompt: "hi"}, 5*time.Second); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 for disallowed delegate capability, got %v", err)
	}

	// Verify receipts were persisted on the receiving host.
	receipts, err := db.NewPeerReceiptRepository(store).List(context.Background(), db.PeerReceiptFilter{Limit: 10})
	if err != nil || len(receipts) < 3 {
		t.Fatalf("expected >= 3 peer_interaction_receipts, got %d (err=%v)", len(receipts), err)
	}
}

func TestTeaming_EndToEndDelegateMemoryAndArtifact(t *testing.T) {
	pipe := &fakePeerPipeline{reply: "Done from arrakis"}
	peers := []core.A2APeerConfig{
		{
			Name:             "mac",
			URL:              "http://unused",
			Token:            "shared-secret-123",
			AuthorityCeiling: "operator",
		},
	}
	srv, _, ws := newTestTeamingServer(t, peers, pipe)
	clientStore := testutil.TempStore(t)
	client := &teaming.Client{SelfName: "mac", Store: clientStore}
	peer := core.A2APeerConfig{Name: "arrakis", URL: srv.URL, Token: "shared-secret-123"}
	ctx := context.Background()

	// 1. Delegate & wait (operator authority ceiling honored).
	job, err := client.DelegateAndWait(ctx, peer, teaming.DelegateRequest{
		Prompt:  "Summarize GPU load",
		Context: "Checking cluster health",
	}, 5*time.Second, 20*time.Millisecond, 5*time.Second)
	if err != nil {
		t.Fatalf("DelegateAndWait failed: %v", err)
	}
	if job.Status != "completed" || job.Output != "Done from arrakis" {
		t.Fatalf("unexpected job: %+v", job)
	}
	if pipe.gotCfg.AuthorityMode != pipeline.AuthorityControlSurface {
		t.Fatalf("expected AuthorityControlSurface for operator ceiling, got %v", pipe.gotCfg.AuthorityMode)
	}

	// 2. Share memory & query it back.
	shared, err := client.ShareMemory(ctx, peer, teaming.MemoryShareRequest{
		Category: "architecture",
		Key:      "teaming_protocol",
		Content:  "Direct A2A v1 over Tailscale with per-peer bearer tokens.",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("ShareMemory failed: %v", err)
	}
	if shared.Source != "peer:mac" {
		t.Fatalf("unexpected share source: %+v", shared)
	}
	qResp, err := client.QueryMemory(ctx, peer, teaming.MemoryQueryRequest{Query: "Tailscale"}, 5*time.Second)
	if err != nil {
		t.Fatalf("QueryMemory failed: %v", err)
	}
	if len(qResp.Items) != 1 || qResp.Items[0].Key != "teaming_protocol" {
		t.Fatalf("unexpected query result: %+v", qResp)
	}

	// 3. Artifact transfer + path traversal rejection.
	payload := []byte("hello from mac workspace\n")
	artResp, err := client.TransferArtifact(ctx, peer, "reports/summary.txt", payload, "daily report", 5*time.Second)
	if err != nil {
		t.Fatalf("TransferArtifact failed: %v", err)
	}
	if artResp.SavedPath != "peer-artifacts/mac/reports/summary.txt" || artResp.Bytes != len(payload) {
		t.Fatalf("unexpected artifact response: %+v", artResp)
	}
	savedBytes, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(artResp.SavedPath)))
	if err != nil || string(savedBytes) != string(payload) {
		t.Fatalf("saved artifact mismatch: err=%v got=%q", err, string(savedBytes))
	}
	if _, err := client.TransferArtifact(ctx, peer, "../escape.txt", payload, "", 5*time.Second); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected 400 for path traversal, got %v", err)
	}

	// 4. Transparency invariant: BOTH inbound (server) and outbound (client) receipts must
	// persist full auditable request & response payloads with direction.
	outReceipts, err := db.NewPeerReceiptRepository(clientStore).List(ctx, db.PeerReceiptFilter{Limit: 20})
	if err != nil || len(outReceipts) == 0 {
		t.Fatalf("expected outbound receipts, got %d (err=%v)", len(outReceipts), err)
	}
	foundDelegateOut := false
	for _, r := range outReceipts {
		if r.Direction != "outbound" {
			t.Fatalf("expected outbound direction, got %q", r.Direction)
		}
		if r.Capability == "outbound:delegate" && strings.Contains(r.RequestPayload, "Summarize GPU load") && strings.Contains(r.ResponsePayload, "job_") {
			foundDelegateOut = true
		}
	}
	if !foundDelegateOut {
		t.Fatalf("outbound delegate receipt missing transparent request/response payload: %+v", outReceipts)
	}
}

func TestAuthenticatePeer_MatchesTokenWhenAgentNameDiffersFromPeerAlias(t *testing.T) {
	peers := []core.A2APeerConfig{
		{Name: "mac", URL: "https://gammu.tailc1ac3e.ts.net", Token: "secret-256bit-token"},
	}
	if _, ok := teaming.AuthenticatePeer(peers, "wrong-token", "mac"); ok {
		t.Fatal("wrong token must never authenticate")
	}
	got, ok := teaming.AuthenticatePeer(peers, "secret-256bit-token", "Duncan")
	if !ok || got.Name != "mac" {
		t.Fatalf("valid bearer token with agent display name handle must authenticate, got (%+v, %v)", got, ok)
	}
}
