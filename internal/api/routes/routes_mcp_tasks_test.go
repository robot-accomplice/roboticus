// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestGetRoutingDataset(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO model_selection_events
		 (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, complexity, user_excerpt, candidates_json, schema_version, created_at)
		 VALUES ('mse1', 'turn-1', 'session-1', 'agent-1', 'api', 'cloud-model', 'metascore', 'cloud-model', '0.8', 'customer asks for deep analysis', '[]', 2, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed model_selection_events: %v", err)
	}
	_, err = store.ExecContext(bgCtx,
		`INSERT INTO inference_costs
		 (id, turn_id, model, provider, cost, tokens_in, tokens_out, cached, latency_ms, quality_score, escalation, created_at)
		 VALUES ('cost1', 'turn-1', 'cloud-model', 'openai', 0.07, 120, 240, 1, 320, 0.91, 1, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed inference_costs: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/models/routing-dataset?limit=10", nil)
	rec := httptest.NewRecorder()

	GetRoutingDataset(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := jsonBody(t, rec)
	rows := body["rows"].([]any)
	if len(rows) != 1 {
		t.Fatalf("rows len = %d, want 1", len(rows))
	}
	row := rows[0].(map[string]any)
	if row["user_excerpt"] != "[redacted]" {
		t.Fatalf("user_excerpt = %v, want redacted", row["user_excerpt"])
	}
	summary := body["summary"].(map[string]any)
	if summary["total_rows"].(float64) != 1 {
		t.Fatalf("summary.total_rows = %v, want 1", summary["total_rows"])
	}
}

func TestGetRoutingDatasetTSVRequiresUserExcerptOptIn(t *testing.T) {
	store := testutil.TempStore(t)
	req := httptest.NewRequest(http.MethodGet, "/api/models/routing-dataset?format=tsv", nil)
	rec := httptest.NewRecorder()

	GetRoutingDataset(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestGetMCPRuntimeAndServerCatalog(t *testing.T) {
	cfg := testConfig()
	cfg.MCP.Servers = []core.MCPServerEntry{
		{Name: "catalog-server", Transport: "stdio", Command: "cat", Enabled: true},
	}

	runtimeReq := httptest.NewRequest(http.MethodGet, "/api/runtime/mcp", nil)
	runtimeRec := httptest.NewRecorder()
	GetMCPRuntime(cfg, nil).ServeHTTP(runtimeRec, runtimeReq)
	if runtimeRec.Code != http.StatusOK {
		t.Fatalf("runtime status = %d, want 200", runtimeRec.Code)
	}
	runtimeBody := jsonBody(t, runtimeRec)
	if runtimeBody["configured_servers"].(float64) != 1 {
		t.Fatalf("configured_servers = %v, want 1", runtimeBody["configured_servers"])
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/mcp/servers", nil)
	listRec := httptest.NewRecorder()
	ListMCPServers(cfg, nil).ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", listRec.Code)
	}
	listBody := jsonBody(t, listRec)
	servers := listBody["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("server count = %d, want 1", len(servers))
	}
	server := servers[0].(map[string]any)
	if server["name"] != "catalog-server" {
		t.Fatalf("server name = %v, want catalog-server", server["name"])
	}
}

func TestGetMCPServerAndTestEndpoint(t *testing.T) {
	cfg := testConfig()
	cfg.MCP.Servers = []core.MCPServerEntry{
		{Name: "broken-stdio", Transport: "stdio", Command: "/definitely/missing-binary", Enabled: true},
	}

	router := chi.NewRouter()
	router.Get("/api/mcp/servers/{name}", GetMCPServer(cfg, nil))
	router.Post("/api/mcp/servers/{name}/test", TestMCPServer(cfg))

	getReq := httptest.NewRequest(http.MethodGet, "/api/mcp/servers/broken-stdio", nil)
	getRec := httptest.NewRecorder()
	router.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get server status = %d, want 200", getRec.Code)
	}

	testReq := httptest.NewRequest(http.MethodPost, "/api/mcp/servers/broken-stdio/test", nil)
	testRec := httptest.NewRecorder()
	router.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusOK {
		t.Fatalf("test server status = %d, want 200", testRec.Code)
	}
	testBody := jsonBody(t, testRec)
	if testBody["ok"] != false {
		t.Fatalf("ok = %v, want false for broken stdio server", testBody["ok"])
	}
}

func TestValidateSSEMCPServer(t *testing.T) {
	const tokenEnv = "ROBOTICUS_TEST_ROUTE_SSE_TOKEN"
	t.Setenv(tokenEnv, "route-token")

	var responseCh = make(chan json.RawMessage, 8)
	router := chi.NewRouter()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: endpoint\ndata: /messages\n\n"))
			flusher.Flush()
			for {
				select {
				case msg := <-responseCh:
					_, _ = w.Write([]byte("data: "))
					_, _ = w.Write(msg)
					_, _ = w.Write([]byte("\n\n"))
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			method, _ := req["method"].(string)
			id := req["id"]
			var result any
			switch method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo": map[string]string{
						"name":    "route-fixture",
						"version": "v1.0.7",
					},
				}
			case "tools/list":
				result = map[string]any{
					"tools": []map[string]any{{
						"name":        "echo",
						"description": "Echo fixture",
						"inputSchema": map[string]any{"type": "object"},
					}},
				}
			case "tools/call":
				result = map[string]any{
					"content": []map[string]any{{"type": "text", "text": "route-ok"}},
					"isError": false,
				}
			default:
				result = map[string]any{}
			}
			respBytes, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  result,
			})
			responseCh <- json.RawMessage(respBytes)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	cfg := testConfig()
	cfg.MCP.Servers = []core.MCPServerEntry{{
		Name:         "vendor-sse",
		Transport:    "sse",
		URL:          srv.URL,
		Enabled:      true,
		AuthTokenEnv: tokenEnv,
	}}

	router.Post("/api/mcp/servers/{name}/validate-sse", ValidateSSEMCPServer(cfg))
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/servers/vendor-sse/validate-sse", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("validate-sse status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["ok"] != true {
		t.Fatalf("ok = %v, want true", body["ok"])
	}
	evidence := body["evidence"].(map[string]any)
	if evidence["server_name"] != "route-fixture" {
		t.Fatalf("server_name = %v", evidence["server_name"])
	}
	if evidence["resolved_post_url"] != srv.URL+"/messages" {
		t.Fatalf("resolved_post_url = %v", evidence["resolved_post_url"])
	}
}

func TestListWorkspaceTasksAndTaskEvents(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO agent_tasks (id, phase, goal, created_at, updated_at)
		 VALUES ('task-1', 'running', 'ship parity', datetime('now'), datetime('now'))`)
	if err != nil {
		t.Fatalf("seed agent_tasks: %v", err)
	}
	_, err = store.ExecContext(bgCtx,
		`INSERT INTO agent_tasks (id, phase, parent_id, goal, created_at, updated_at)
		 VALUES ('task-1-sub', 'pending', 'task-1', 'write tests', datetime('now'), datetime('now'))`)
	if err != nil {
		t.Fatalf("seed subtask: %v", err)
	}
	_, err = store.ExecContext(bgCtx,
		`INSERT INTO task_events (id, task_id, parent_task_id, assigned_to, event_type, payload_json, created_at)
		 VALUES ('evt-1', 'task-1', '', 'orchestrator', 'running', '{"step":"implement"}', datetime('now'))`)
	if err != nil {
		t.Fatalf("seed task_events: %v", err)
	}

	taskReq := httptest.NewRequest(http.MethodGet, "/api/workspace/tasks", nil)
	taskRec := httptest.NewRecorder()
	ListWorkspaceTasks(store).ServeHTTP(taskRec, taskReq)
	if taskRec.Code != http.StatusOK {
		t.Fatalf("task status = %d, want 200", taskRec.Code)
	}
	taskBody := jsonBody(t, taskRec)
	tasks := taskBody["tasks"].([]any)
	if len(tasks) != 2 {
		t.Fatalf("tasks len = %d, want 2", len(tasks))
	}

	eventReq := httptest.NewRequest(http.MethodGet, "/api/admin/task-events?task_id=task-1", nil)
	eventRec := httptest.NewRecorder()
	GetTaskEvents(store).ServeHTTP(eventRec, eventReq)
	if eventRec.Code != http.StatusOK {
		t.Fatalf("event status = %d, want 200", eventRec.Code)
	}
	eventBody := jsonBody(t, eventRec)
	events := eventBody["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("events len = %d, want 1", len(events))
	}
	if events[0].(map[string]any)["event_type"] != "running" {
		t.Fatalf("event_type = %v, want running", events[0].(map[string]any)["event_type"])
	}
}

func TestGetWorkspaceTaskBoard_MatchesPersistedBoardRepository(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	repo := db.NewTaskBoardRepository(store)
	if _, err := repo.RecordWorkOutputTask(ctx, "sess-1", "Write quarterly report", "Saved report.md", "done", "Bot", "", 4); err != nil {
		t.Fatalf("RecordWorkOutputTask: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/workspace/tasks/board", nil)
	rec := httptest.NewRecorder()
	GetWorkspaceTaskBoard(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	body := jsonBody(t, rec)
	lanes, ok := body["lanes"].([]any)
	if !ok || len(lanes) != 2 {
		t.Fatalf("lanes = %v, want 2 lanes (agent_work + durable)", body["lanes"])
	}
	agentLane := lanes[0].(map[string]any)
	if agentLane["key"] != db.LaneAgentWork {
		t.Fatalf("first lane key = %v, want %q", agentLane["key"], db.LaneAgentWork)
	}
	cols := agentLane["columns"].([]any)
	if len(cols) != 1 {
		t.Fatalf("agent_work columns = %v, want 1 done column", cols)
	}
}
