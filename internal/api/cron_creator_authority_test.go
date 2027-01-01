package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// The HTTP API cannot authenticate its caller, so it ships at Peer (security.api_authority).
// Cron jobs written over REST record that, not Operator, both with the shipped config and with
// no config at all (core.DefaultClaimSecurityConfig would say Operator there).
func TestAPIAuthority_DefaultIsPeer(t *testing.T) {
	defaults := core.DefaultConfig()
	if got := apiAuthority(&AppState{Config: &defaults}); got != core.AuthorityPeer {
		t.Fatalf("default config API authority = %v; want Peer", got)
	}
	if got := apiAuthority(&AppState{}); got != core.AuthorityPeer {
		t.Fatalf("no-config API authority = %v; missing config must not raise it above the shipped Peer", got)
	}
	raised := core.DefaultConfig()
	raised.Security.APIAuthority = "Operator"
	if got := apiAuthority(&AppState{Config: &raised}); got != core.AuthorityOperator {
		t.Fatalf("operator-configured API authority = %v; the operator's explicit setting must govern", got)
	}
}

// The dashboard's control channel acts as the operator, so jobs it writes record the
// control-surface authority, and its updates do not lower an operator job.
func TestWebSocketControl_CronCreateRecordsControlSurfaceAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlCronCreate,
		Patch: map[string]any{
			"request_id": "r1", "name": "dash-job", "schedule_kind": "cron", "schedule_expr": "0 8 * * *",
			"agent_id": "duncan", "payload_json": `{}`,
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	msg := handleWebSocketControl(ctx, WSHandlerDeps{Store: store}, createPayload)
	id, _ := msg.Data.(map[string]any)["id"].(string)
	if msg.Type != "cron.create.response" || id == "" {
		t.Fatalf("create failed: %s %#v", msg.Type, msg.Data)
	}
	repo := db.NewCronRepository(store)
	if got, err := repo.CreatorAuthority(ctx, id); err != nil || got != core.AuthorityOperator {
		t.Fatalf("control-channel job creator authority = %v (err %v); want Operator", got, err)
	}

	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlCronUpdate,
		Patch:   map[string]any{"request_id": "r2", "id": id, "payload_json": `{}`},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if msg := handleWebSocketControl(ctx, WSHandlerDeps{Store: store}, updatePayload); msg.Type != "cron.update.response" {
		t.Fatalf("update failed: %s %#v", msg.Type, msg.Data)
	}
	if got, err := repo.CreatorAuthority(ctx, id); err != nil || got != core.AuthorityOperator {
		t.Fatalf("control-channel update moved creator authority to %v (err %v); want Operator", got, err)
	}
}

// The dashboard channel must refuse a requires_feature no installed manifest declares.
func TestWebSocketControl_CronCreateRejectsUndeclaredFeature(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(t.TempDir(), "roboticus.db")
	payload, err := json.Marshal(ControlCommand{
		Command: controlCronCreate,
		Patch: map[string]any{
			"request_id": "r1", "name": "typo-job", "schedule_kind": "cron", "schedule_expr": "0 8 * * *",
			"agent_id": "duncan", "payload_json": `{}`, "requires_feature": "linear_snyc",
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Config: &cfg}, payload)
	if msg.Type != "cron.create.error" {
		t.Fatalf("type = %s, want cron.create.error: %#v", msg.Type, msg.Data)
	}
	if !strings.Contains(fmt.Sprint(msg.Data), "linear_snyc") {
		t.Fatalf("error must name the feature: %#v", msg.Data)
	}
	var n int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM cron_jobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rejected job was stored: n=%d err=%v", n, err)
	}
}
