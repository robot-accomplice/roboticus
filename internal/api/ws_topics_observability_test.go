// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

func TestBuildTopicSnapshots_StatsUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached)
		 VALUES ('c1', 'deepseek-v4', 'deepseek', 100, 50, 0.01, 1)`); err != nil {
		t.Fatalf("seed cost: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO abuse_events (id, actor_id, origin, channel, signal_type, severity, action_taken, score, created_at)
		 VALUES ('a1', 'user1', 'api', 'web', 'rate_burst', 'low', 'allow', 0.15, datetime('now'))`); err != nil {
		t.Fatalf("seed abuse event: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, created_at)
		 VALUES ('ms1', 't1', 's1', 'a1', 'api', 'deepseek-v4', 'heuristic', 'deepseek-v4', 'hello', '[]', datetime('now'))`); err != nil {
		t.Fatalf("seed model selection: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicStats]
	if !ok {
		t.Fatal("stats topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("stats snapshot type = %T", snapshot())
	}
	costs, ok := payload["costs"].(map[string]any)
	if !ok {
		t.Fatalf("costs type = %T", payload["costs"])
	}
	cache, ok := payload["cache"].(map[string]any)
	if !ok {
		t.Fatalf("cache type = %T", payload["cache"])
	}
	timeseries, ok := payload["timeseries"].(map[string]any)
	if !ok {
		t.Fatalf("timeseries type = %T", payload["timeseries"])
	}
	throttle, ok := payload["throttle"].(map[string]any)
	if !ok {
		t.Fatalf("throttle type = %T", payload["throttle"])
	}
	if len(costs["costs"].([]map[string]any)) != 1 {
		t.Fatalf("cost rows = %#v, want one row", costs["costs"])
	}
	if cache["cached_entries"] != int64(0) {
		t.Fatalf("cached_entries = %v, want 0 (semantic cache removed in v1.1.1)", cache["cached_entries"])
	}
	if len(timeseries["labels"].([]any)) == 0 {
		t.Fatalf("timeseries labels = %#v, want at least one bucket", timeseries["labels"])
	}
	if throttle["total_events"] != int64(1) {
		t.Fatalf("total_events = %v, want 1", throttle["total_events"])
	}
	transactions, ok := payload["transactions"].(map[string]any)
	if !ok {
		t.Fatalf("transactions type = %T", payload["transactions"])
	}
	if _, ok := transactions["transactions"]; !ok {
		t.Fatalf("transactions payload missing rows: %#v", transactions)
	}
	efficiency, ok := payload["efficiency"].(map[string]any)
	if !ok {
		t.Fatalf("efficiency type = %T", payload["efficiency"])
	}
	if _, ok := efficiency["cache_hit_rate"]; !ok {
		t.Fatalf("efficiency payload missing cache_hit_rate: %#v", efficiency)
	}
	capacity, ok := payload["capacity"].(map[string]any)
	if !ok {
		t.Fatalf("capacity type = %T", payload["capacity"])
	}
	if _, ok := capacity["providers"]; !ok {
		t.Fatalf("capacity payload missing providers: %#v", capacity)
	}
	modelSelections, ok := payload["model_selections"].(map[string]any)
	if !ok {
		t.Fatalf("model_selections type = %T", payload["model_selections"])
	}
	events, ok := modelSelections["events"].([]map[string]any)
	if !ok {
		t.Fatalf("model selections events type = %T", modelSelections["events"])
	}
	if len(events) != 1 || events[0]["selected_model"] != "deepseek-v4" {
		t.Fatalf("model selections events = %#v, want deepseek-v4 row", events)
	}
	exerciseRuns, ok := payload["exercise_runs"].(map[string]any)
	if !ok {
		t.Fatalf("exercise_runs type = %T", payload["exercise_runs"])
	}
	if _, ok := exerciseRuns["runs"]; !ok {
		t.Fatalf("exercise_runs payload missing runs: %#v", exerciseRuns)
	}
	exerciseScorecard, ok := payload["exercise_scorecard"].(map[string]any)
	if !ok {
		t.Fatalf("exercise_scorecard type = %T", payload["exercise_scorecard"])
	}
	if _, ok := exerciseScorecard["entries"]; !ok {
		t.Fatalf("exercise_scorecard payload missing entries: %#v", exerciseScorecard)
	}
}

func TestBuildTopicSnapshots_StatsDoesNotReplayDBBackedStatsHandlers(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler(routes.GetTransactions",
		"invokeHandler(routes.GetEfficiency",
		"invokeHandler(routes.GetCapacity",
		"invokeHandler(routes.GetModelSelections",
		"invokeHandler(routes.ListExerciseRuns",
		"invokeHandler(routes.GetExerciseScorecard",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("stats topic retained handler replay %q", forbidden)
		}
	}
}

func TestBuildTopicSnapshots_RecommendationsUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms)
		 VALUES ('c1', 'deepseek-v4', 'deepseek', 3000, 2500, 0.10, 0, 2000)`); err != nil {
		t.Fatalf("seed cost: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicRecommendations]
	if !ok {
		t.Fatal("recommendations topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("recommendations snapshot type = %T", snapshot())
	}
	recommendations, ok := payload["recommendations"].([]map[string]any)
	if !ok {
		t.Fatalf("recommendations type = %T", payload["recommendations"])
	}
	if len(recommendations) == 0 {
		t.Fatalf("recommendations = %#v, want at least one recommendation", recommendations)
	}
}

func TestBuildTopicSnapshots_RecommendationsDoesNotReplayHandler(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	if strings.Contains(string(raw), "invokeHandler(routes.GetRecommendations") {
		t.Fatal("recommendations topic retained handler replay")
	}
}

func TestBuildTopicSnapshots_TracesUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json)
		 VALUES ('pt1', 'turn1', 'sess1', 'web', 25, '[{"name":"inference"}]')`); err != nil {
		t.Fatalf("seed trace: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('sess1', 'a1', 'test')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id) VALUES ('turn1', 'sess1')`); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	// The Observability → Delegation view reads agent_delegation_outcomes (the table the
	// orchestrator actually writes), aliasing parent_task_id->turn_id, status->pattern, and
	// status='completed'->success. Seed that table so the producer surfaces the row.
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, result_summary, duration_ms, created_at)
		 VALUES ('do1', 'turn1', 'agent-a', 'completed', 'summarize', 50, datetime('now'))`); err != nil {
		t.Fatalf("seed delegation outcome: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicTraces]
	if !ok {
		t.Fatal("traces topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("traces snapshot type = %T", snapshot())
	}
	observability, ok := payload["observability"].(map[string]any)
	if !ok {
		t.Fatalf("observability type = %T", payload["observability"])
	}
	traces, ok := observability["traces"].([]map[string]any)
	if !ok {
		t.Fatalf("observability traces type = %T", observability["traces"])
	}
	if len(traces) != 1 || traces[0]["turn_id"] != "turn1" {
		t.Fatalf("observability traces = %#v, want turn1 row", traces)
	}
	if traces[0]["stage_count"] != 1 {
		t.Fatalf("observability stage_count = %v, want 1", traces[0]["stage_count"])
	}
	if stages, ok := traces[0]["stages"].([]any); !ok || len(stages) != 1 {
		t.Fatalf("observability stages = %#v, want one parsed stage", traces[0]["stages"])
	}
	raw, ok := payload["raw"].(map[string]any)
	if !ok {
		t.Fatalf("raw type = %T", payload["raw"])
	}
	rawTraces, ok := raw["traces"].([]map[string]any)
	if !ok {
		t.Fatalf("raw traces type = %T", raw["traces"])
	}
	if len(rawTraces) != 1 || rawTraces[0]["session_id"] != "sess1" {
		t.Fatalf("raw traces = %#v, want session-preserving row", rawTraces)
	}
	if rawTraces[0]["stage_count"] != 1 {
		t.Fatalf("raw stage_count = %v, want 1", rawTraces[0]["stage_count"])
	}
	if stages, ok := rawTraces[0]["stages"].([]any); !ok || len(stages) != 1 {
		t.Fatalf("raw stages = %#v, want one parsed stage", rawTraces[0]["stages"])
	}
	delegation, ok := payload["delegation"].(map[string]any)
	if !ok {
		t.Fatalf("delegation type = %T", payload["delegation"])
	}
	outcomes, ok := delegation["outcomes"].(map[string]any)
	if !ok {
		t.Fatalf("delegation outcomes type = %T", delegation["outcomes"])
	}
	rows, ok := outcomes["outcomes"].([]map[string]any)
	if !ok {
		t.Fatalf("delegation outcome rows type = %T", outcomes["outcomes"])
	}
	if len(rows) != 1 || rows[0]["turn_id"] != "turn1" {
		t.Fatalf("delegation outcomes = %#v, want turn1 row", rows)
	}
}

func TestBuildTopicSnapshots_TracesDoesNotReplayTraceListHandlers(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler(routes.ListObservabilityTraces",
		"invokeHandler(routes.ListTraces",
		"invokeHandler(routes.DelegationOutcomes",
		"invokeHandler(routes.DelegationStats",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("traces topic retained handler replay %q", forbidden)
		}
	}
}

func TestBuildTopicSnapshots_ServicesUsesSharedProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES ('svc1', 'token-swap', 'user', '{}', 'pending', 1.25, 'USDC', '0xabc', datetime('now', '+1 hour'))`); err != nil {
		t.Fatalf("seed service request: %v", err)
	}

	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	snapshot, ok := snapshots[TopicServices]
	if !ok {
		t.Fatal("services topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("services snapshot type = %T", snapshot())
	}
	swaps, ok := payload["swaps"].(map[string]any)
	if !ok {
		t.Fatalf("swaps type = %T", payload["swaps"])
	}
	tasks, ok := swaps["swap_tasks"].([]map[string]any)
	if !ok {
		t.Fatalf("swap_tasks type = %T", swaps["swap_tasks"])
	}
	if len(tasks) != 1 || tasks[0]["service_id"] != "token-swap" {
		t.Fatalf("swap tasks = %#v, want token-swap row", tasks)
	}
}

func TestBuildTopicSnapshots_ServicesDoesNotReplayWalletHandlers(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler(routes.GetSwaps",
		"invokeHandler(routes.GetTaxPayouts",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("services topic retained handler replay %q", forbidden)
		}
	}
}

func TestBuildTopicSnapshots_ConfigUsesSharedProducersWhereAvailable(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	for _, forbidden := range []string{
		"invokeHandler(routes.GetCapabilities",
		"invokeHandler(routes.GetConfigSchema",
		"invokeHandler(routes.KeystoreStatus",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("config topic retained handler replay %q", forbidden)
		}
	}

	cfg := core.DefaultConfig()
	snapshots := BuildTopicSnapshots(&AppState{Config: &cfg})
	snapshot, ok := snapshots[TopicConfig]
	if !ok {
		t.Fatal("config topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("config snapshot type = %T", snapshot())
	}
	if payload["capabilities"] == nil || payload["schema"] == nil || payload["keystore"] == nil {
		t.Fatalf("config snapshot missing capabilities/schema/keystore: %#v", payload)
	}
}

func TestBuildTopicSnapshots_ConfigIncludesProviderKeyStatus(t *testing.T) {
	tmp := t.TempDir()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(tmp, "keystore.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set(core.CanonicalProviderKeystoreName("anthropic"), "secret"); err != nil {
		t.Fatalf("set key: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.Providers["anthropic"] = core.ProviderConfig{
		URL:      "https://example.invalid",
		Tier:     "T2",
		Format:   "openai",
		ChatPath: "/v1/chat/completions",
	}
	snapshots := BuildTopicSnapshots(&AppState{Config: &cfg, Keystore: ks})
	payload, ok := snapshots[TopicConfig]().(map[string]any)
	if !ok {
		t.Fatalf("config snapshot type = %T", snapshots[TopicConfig]())
	}
	configView, ok := payload["config"].(map[string]any)
	if !ok {
		t.Fatalf("config view type = %T", payload["config"])
	}
	providers, ok := configView["providers"].(map[string]any)
	if !ok {
		t.Fatalf("providers view type = %T", configView["providers"])
	}
	anthropic, ok := providers["anthropic"].(map[string]any)
	if !ok {
		t.Fatalf("anthropic provider view type = %T", providers["anthropic"])
	}
	if got := anthropic["_key_status"]; got != "configured" {
		t.Fatalf("anthropic key status = %v, want configured", got)
	}
	if got := anthropic["_key_source"]; got != "keystore" {
		t.Fatalf("anthropic key source = %v, want keystore", got)
	}
}

func TestBuildTopicSnapshots_MediaDevicesUsesRuntimeProducer(t *testing.T) {
	raw, err := os.ReadFile("ws_topics.go")
	if err != nil {
		t.Fatalf("read ws_topics.go: %v", err)
	}
	source := string(raw)
	if strings.Contains(source, "invokeHandler") && strings.Contains(source, "TopicMediaDevices") {
		t.Fatal("media device topic must not replay HTTP handlers")
	}
	if !strings.Contains(source, "mediadevices.DefaultService") {
		t.Fatal("media device topic must use the runtime media device producer")
	}

	cfg := core.DefaultConfig()
	snapshots := BuildTopicSnapshots(&AppState{Config: &cfg})
	if _, ok := snapshots[TopicMediaDevices]; !ok {
		t.Fatal("media device topic snapshot missing")
	}
}

func TestBuildTopicSnapshots_WorkspaceUsesSharedRosterProducer(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, enabled, created_at)
		 VALUES ('sa1', 'researcher', 'Researcher', 'gpt-4', 'specialist', 'does research', 1, datetime('now'))`); err != nil {
		t.Fatalf("seed subagent: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.Agent.ID = "duncan"
	cfg.Agent.Name = "Duncan"
	cfg.Models.Primary = "deepseek/deepseek-v4-flash"

	snapshots := BuildTopicSnapshots(&AppState{Store: store, Config: &cfg})
	snapshot, ok := snapshots[TopicWorkspace]
	if !ok {
		t.Fatal("workspace topic snapshot missing")
	}
	payload, ok := snapshot().(map[string]any)
	if !ok {
		t.Fatalf("workspace snapshot type = %T, want map", snapshot())
	}
	agents, ok := payload["agents"].([]map[string]any)
	if !ok {
		t.Fatalf("agents type = %T", payload["agents"])
	}
	if len(agents) != 2 {
		t.Fatalf("agents = %d, want orchestrator + subagent", len(agents))
	}
	if agents[0]["role"] != "orchestrator" || agents[0]["name"] != "duncan" {
		t.Fatalf("first agent = %#v, want duncan orchestrator", agents[0])
	}
	if agents[1]["name"] != "researcher" {
		t.Fatalf("second agent = %#v, want researcher", agents[1])
	}
	if agents[1]["role"] != "subagent" {
		t.Fatalf("workspace subagent role = %v, want normalized subagent", agents[1]["role"])
	}
	if agents[1]["source_role"] != "specialist" {
		t.Fatalf("workspace subagent source_role = %v, want specialist", agents[1]["source_role"])
	}
}
