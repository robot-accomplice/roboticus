// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/pipeline"
	"roboticus/internal/wallet/wallettest"
	"roboticus/internal/testutil"
)

func TestWebSocketControl_SessionLifecycleUsesSharedProducers(t *testing.T) {
	store := testutil.TempStore(t)
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsCreate,
		Patch: map[string]any{
			"request_id": "r-create",
			"agent_id":   "duncan",
			"scope":      "dashboard",
		},
	})
	if err != nil {
		t.Fatalf("marshal create: %v", err)
	}
	createMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, createPayload)
	if createMsg.Type != "sessions.create.response" {
		t.Fatalf("create type = %q data=%#v", createMsg.Type, createMsg.Data)
	}
	createData := createMsg.Data.(map[string]any)
	sessionID, _ := createData["session_id"].(string)
	if sessionID == "" || createData["request_id"] != "r-create" {
		t.Fatalf("create data = %#v", createData)
	}

	detailPayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsDetail,
		Patch: map[string]any{
			"request_id": "r-detail",
			"session_id": sessionID,
		},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	detailMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, detailPayload)
	if detailMsg.Type != "sessions.detail.response" {
		t.Fatalf("detail type = %q data=%#v", detailMsg.Type, detailMsg.Data)
	}
	detailData := detailMsg.Data.(map[string]any)
	if detailData["request_id"] != "r-detail" || detailData["session"] == nil {
		t.Fatalf("detail data = %#v", detailData)
	}

	archivePayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsArchive,
		Patch:   map[string]any{"session_id": sessionID},
	})
	if err != nil {
		t.Fatalf("marshal archive: %v", err)
	}
	archiveMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, archivePayload)
	if archiveMsg.Type != "sessions.archive.response" {
		t.Fatalf("archive type = %q data=%#v", archiveMsg.Type, archiveMsg.Data)
	}
}

func TestWebSocketControl_CronLifecycleUsesSharedProducers(t *testing.T) {
	store := testutil.TempStore(t)
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlCronCreate,
		Patch: map[string]any{
			"request_id":    "r-cron-create",
			"name":          "daily-brief",
			"schedule_kind": "cron",
			"schedule_expr": "0 8 * * *",
			"agent_id":      "duncan",
			"payload_json":  `{"action":"agent_task","task":"brief me"}`,
			// Output-generating job needs a real delivery channel (creation-time validation).
			"delivery_mode":      "push",
			"delivery_channel":   "discord",
			"delivery_recipient": "ops",
		},
	})
	if err != nil {
		t.Fatalf("marshal cron create: %v", err)
	}
	createMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, createPayload)
	if createMsg.Type != "cron.create.response" {
		t.Fatalf("create type = %q data=%#v", createMsg.Type, createMsg.Data)
	}
	cronID, _ := createMsg.Data.(map[string]any)["id"].(string)
	if cronID == "" {
		t.Fatalf("create data missing id: %#v", createMsg.Data)
	}

	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlCronUpdate,
		Patch: map[string]any{
			"request_id":    "r-cron-update",
			"id":            cronID,
			"name":          "daily-security-briefing",
			"schedule_kind": "cron",
			"schedule_expr": "0 9 * * *",
			"payload_json":  `{"action":"agent_task","task":"security brief"}`,
		},
	})
	if err != nil {
		t.Fatalf("marshal cron update: %v", err)
	}
	updateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, updatePayload)
	if updateMsg.Type != "cron.update.response" {
		t.Fatalf("update type = %q data=%#v", updateMsg.Type, updateMsg.Data)
	}

	payload, err := cronstate.ReadJobs(context.Background(), store)
	if err != nil {
		t.Fatalf("read cron jobs: %v", err)
	}
	jobs := payload["jobs"].([]any)
	if len(jobs) != 1 || jobs[0].(map[string]any)["name"] != "daily-security-briefing" {
		t.Fatalf("cron jobs = %#v", jobs)
	}

	deletePayload, err := json.Marshal(ControlCommand{
		Command: controlCronDelete,
		Patch:   map[string]any{"request_id": "r-cron-delete", "id": cronID},
	})
	if err != nil {
		t.Fatalf("marshal cron delete: %v", err)
	}
	deleteMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, deletePayload)
	if deleteMsg.Type != "cron.delete.response" {
		t.Fatalf("delete type = %q data=%#v", deleteMsg.Type, deleteMsg.Data)
	}
}

func TestWebSocketControl_CronRunUsesWorkerLifecycle(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
		 VALUES ('cron-run', 'run me', 1, 'cron', '0 * * * *', 'agent1', '{"task":"run"}')`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s-cron",
		MessageID: "m-cron",
		TurnID:    "t-cron",
		Content:   "ran",
		Model:     "test/model",
	}}
	runPayload, err := json.Marshal(ControlCommand{
		Command: controlCronRun,
		Patch:   map[string]any{"request_id": "r-cron-run", "id": "cron-run"},
	})
	if err != nil {
		t.Fatalf("marshal cron run: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Pipeline: runner, AgentName: "Duncan"}, runPayload)
	if msg.Type != "cron.run.response" {
		t.Fatalf("run type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.cfg.ChannelLabel != "cron" {
		t.Fatalf("channel label = %q, want cron", runner.cfg.ChannelLabel)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-cron-run" || data["output_text"] != "ran" {
		t.Fatalf("run data = %#v", data)
	}
	var runCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM cron_runs WHERE job_id = 'cron-run'`).Scan(&runCount); err != nil {
		t.Fatalf("query cron runs: %v", err)
	}
	if runCount != 1 {
		t.Fatalf("cron run count = %d, want 1", runCount)
	}
}

func TestWebSocketControl_AgentMessageUsesDashboardPreset(t *testing.T) {
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s1",
		MessageID: "m1",
		Content:   "hello",
		Model:     "test/model",
	}}
	payload, err := json.Marshal(ControlCommand{
		Command: controlAgentMessageSend,
		Patch: map[string]any{
			"request_id": "r-send",
			"content":    "hello",
			"session_id": "s1",
			"agent_id":   "duncan",
		},
	})
	if err != nil {
		t.Fatalf("marshal send: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Pipeline: runner, AgentName: "Duncan"}, payload)
	if msg.Type != "agent.message.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.cfg.ChannelLabel != "dashboard" {
		t.Fatalf("channel label = %q, want dashboard", runner.cfg.ChannelLabel)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-send" {
		t.Fatalf("response data = %#v", data)
	}
}

func TestWebSocketControl_AgentMessageCarriesMediaThroughPipeline(t *testing.T) {
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s1",
		MessageID: "m1",
		Content:   "described",
		Model:     "test/model",
	}}
	payload, err := json.Marshal(ControlCommand{
		Command: controlAgentMessageSend,
		Patch: map[string]any{
			"request_id": "r-send",
			"content":    "Describe this image.",
			"session_id": "s1",
			"agent_id":   "duncan",
			"media": []map[string]any{{
				"type":         "image",
				"filename":     "scene.jpg",
				"content_type": "image/jpeg",
				"data":         "aW1hZ2UtYnl0ZXM=",
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal send: %v", err)
	}
	cfg := core.DefaultConfig()
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Pipeline: runner, AgentName: "Duncan"}, payload)
	if msg.Type != "agent.message.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.input.Content != "Describe this image." {
		t.Fatalf("content = %q", runner.input.Content)
	}
	if len(runner.input.ContentParts) != 2 {
		t.Fatalf("content parts len = %d, want text + image", len(runner.input.ContentParts))
	}
	if runner.input.ContentParts[1].Type != "image_base64" || runner.input.ContentParts[1].Name != "scene.jpg" {
		t.Fatalf("image part = %#v", runner.input.ContentParts[1])
	}
}

func TestWebSocketReadLimitAllowsConfiguredMediaPayloads(t *testing.T) {
	cfg := core.DefaultConfig()
	got := websocketReadLimitBytes(&cfg)
	mediaBytes := cfg.Multimodal.MaxImageSizeBytes +
		cfg.Multimodal.MaxAudioSizeBytes +
		cfg.Multimodal.MaxVideoSizeBytes +
		cfg.Multimodal.MaxDocumentSizeBytes
	wantMin := int64(float64(mediaBytes)*base64ExpansionRatio) + websocketReadLimitOverheadBytes
	if got < wantMin {
		t.Fatalf("read limit = %d, want at least configured media payload budget %d", got, wantMin)
	}
}

func TestWebSocketControl_TurnFeedbackUsesSessionState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnFeedback,
		Patch: map[string]any{
			"request_id": "r-feedback",
			"turn_id":    "t1",
			"session_id": "s1",
			"grade":      4,
			"comment":    "useful",
		},
	})
	if err != nil {
		t.Fatalf("marshal feedback: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.feedback.response" {
		t.Fatalf("feedback type = %q data=%#v", msg.Type, msg.Data)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM turn_feedback WHERE turn_id = 't1' AND grade = 4 AND comment = 'useful'`).Scan(&count); err != nil {
		t.Fatalf("query feedback: %v", err)
	}
	if count != 1 {
		t.Fatalf("feedback count = %d, want 1", count)
	}
}

func TestWebSocketControl_TurnAnalyzeUsesTurnState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'test/model', 100, 50, 0.01)`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnAnalyze,
		Patch:   map[string]any{"request_id": "r-analyze", "turn_id": "t1"},
	})
	if err != nil {
		t.Fatalf("marshal analyze: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.analyze.response" {
		t.Fatalf("analyze type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-analyze" {
		t.Fatalf("analyze data = %#v", data)
	}
	if data["turn_id"] != "t1" {
		t.Fatalf("turn id = %#v, want t1", data["turn_id"])
	}
}

func TestWebSocketControl_TurnDetailUsesTurnState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'test/model', 5001, 25, 0.01)`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
		 VALUES ('t1', 'L1', 4096, 100, 200, 300, 4, 'test/model')`); err != nil {
		t.Fatalf("insert context snapshot: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
		 VALUES ('tc1', 't1', 'read_file', '{}', 'ok', 'success', 7, datetime('now'))`); err != nil {
		t.Fatalf("insert tool call: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json)
		 VALUES ('ms1', 't1', 's1', 'a1', 'web', 'test/model', 'routed', 'test/model', 'hello', '["test/model"]')`); err != nil {
		t.Fatalf("insert model selection: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnDetail,
		Patch:   map[string]any{"request_id": "r-detail", "turn_id": "t1"},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.detail.response" {
		t.Fatalf("detail type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-detail" || data["turn_id"] != "t1" {
		t.Fatalf("detail data = %#v", data)
	}
	if data["context"] == nil || data["tools"] == nil || data["tips"] == nil || data["model_selection"] == nil {
		t.Fatalf("detail missing expected sections: %#v", data)
	}
}

func TestWebSocketControl_RecommendationsGenerateUsesStatsState(t *testing.T) {
	store := testutil.TempStore(t)
	payload, err := json.Marshal(ControlCommand{
		Command: controlRecommendations,
		Patch:   map[string]any{"request_id": "r-rec", "period": "7d"},
	})
	if err != nil {
		t.Fatalf("marshal recommendations: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "recommendations.generate.response" {
		t.Fatalf("recommendations type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-rec" {
		t.Fatalf("recommendations data = %#v", data)
	}
	if data["analysis_generated_at"] == "" || data["message"] == "" {
		t.Fatalf("recommendations generation missing visible analysis data: %#v", data)
	}
	if _, ok := data["actions"].([]any); !ok {
		t.Fatalf("actions = %#v, want array", data["actions"])
	}
}

func TestWebSocketControl_ServiceTaskTransitionUsesWalletState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES ('svc1', 'token-swap', 'user', '{}', 'pending', 1.25, 'USDC', '0xabc', datetime('now', '+1 hour'))`); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlServiceTask,
		Patch:   map[string]any{"request_id": "r-service", "id": "svc1", "status": "in_progress"},
	})
	if err != nil {
		t.Fatalf("marshal service transition: %v", err)
	}
	bus := NewEventBus(1)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Bus: bus}, payload)
	if msg.Type != "service_task.transition.response" {
		t.Fatalf("service transition type = %q data=%#v", msg.Type, msg.Data)
	}
	select {
	case raw := <-events:
		var event map[string]any
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatalf("unmarshal services event: %v", err)
		}
		if event["type"] != TopicServices+".changed" {
			t.Fatalf("event type = %v, want %s.changed", event["type"], TopicServices)
		}
	case <-time.After(time.Second):
		t.Fatal("service transition did not notify services topic")
	}
	var status string
	if err := store.QueryRowContext(context.Background(), `SELECT status FROM service_requests WHERE id = 'svc1'`).Scan(&status); err != nil {
		t.Fatalf("query service status: %v", err)
	}
	if status != "in_progress" {
		t.Fatalf("service status = %q, want in_progress", status)
	}
	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	services := snapshots[TopicServices]().(map[string]any)
	swaps := services["swaps"].(map[string]any)
	tasks := swaps["swap_tasks"].([]map[string]any)
	if len(tasks) != 1 || tasks[0]["status"] != "in_progress" {
		t.Fatalf("refreshed service snapshot tasks = %#v, want in_progress", tasks)
	}
}

func TestWebSocketControl_ServiceTaskTransitionPersistsEvidence(t *testing.T) {
	txHashEvidence := "0x" + strings.Repeat("cd", 32)
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES ('svc-evidence', 'token-swap', 'user', '{}', 'quoted', 1.25, 'USDC', ?, datetime('now', '+1 hour'))`, wallettest.FakePayee); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlServiceTask,
		Patch: map[string]any{
			"id":              "svc-evidence",
			"status":          "payment_verified",
			"payment_tx_hash": txHashEvidence,
			// The proof must match the quote; recipient case is not significant.
			"paid_amount": 1.25,
			"recipient":   strings.ToUpper(wallettest.FakePayee[:2]) + strings.ToUpper(wallettest.FakePayee[2:]),
		},
	})
	if err != nil {
		t.Fatalf("marshal service transition: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Config: wallettest.FakeUSDCChainConfig(t, 1_250_000)}, payload)
	if msg.Type != "service_task.transition.response" {
		t.Fatalf("service transition type = %q data=%#v", msg.Type, msg.Data)
	}
	var status, txHash, verifiedAt string
	if err := store.QueryRowContext(context.Background(), `SELECT status, COALESCE(payment_tx_hash, ''), COALESCE(payment_verified_at, '') FROM service_requests WHERE id = 'svc-evidence'`).Scan(&status, &txHash, &verifiedAt); err != nil {
		t.Fatalf("query service evidence: %v", err)
	}
	if status != "payment_verified" || txHash != txHashEvidence || verifiedAt == "" {
		t.Fatalf("service evidence = status:%q tx:%q verified:%q", status, txHash, verifiedAt)
	}
}
