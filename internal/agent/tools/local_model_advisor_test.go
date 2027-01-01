package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// TestLocalModelToolsClassification pins the confinement contract: the recommend
// tool is read-only (usable for grounding even in read-only contexts), the set tool
// is a config-write that makes execution progress (gated, not read-only).
func TestLocalModelToolsClassification(t *testing.T) {
	if !IsReadOnlyExploration("recommend_local_model") {
		t.Error("recommend_local_model must be read-only exploration")
	}
	if MakesExecutionProgress("recommend_local_model") {
		t.Error("recommend_local_model must not be an execution-progress action")
	}
	if IsReadOnlyExploration("set_local_model") {
		t.Error("set_local_model must NOT be read-only")
	}
	if !MakesExecutionProgress("set_local_model") {
		t.Error("set_local_model must make execution progress (config write)")
	}
}

// TestRecommendLocalModelTool proves the recommendation is grounded in detected
// hardware: the returned recommended_id matches the deterministic selector for the
// injected RAM, and the catalog is reported.
func TestRecommendLocalModelTool(t *testing.T) {
	restore := hostsampler.SetSamplerForTests(func(context.Context) hostresources.Snapshot {
		return hostresources.Snapshot{MemoryTotalBytes: 16 * llm.GiB}
	})
	defer restore()

	res, err := NewRecommendLocalModelTool().Execute(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, res.Output)
	}
	if out["recommended_id"] != llm.SelectChatModel(16*llm.GiB).ID {
		t.Errorf("recommended_id = %v, want %v", out["recommended_id"], llm.SelectChatModel(16*llm.GiB).ID)
	}
	if out["ram_detected"] != true {
		t.Errorf("ram_detected = %v, want true", out["ram_detected"])
	}
	if cat, ok := out["catalog"].([]any); !ok || len(cat) == 0 {
		t.Errorf("catalog missing or empty: %v", out["catalog"])
	}
}

// TestSetLocalModelTool covers the apply path: a valid catalog id writes the config
// (verified via reload); an unknown id and a nil store both error rather than
// silently pinning something wrong.
func TestSetLocalModelTool(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}

	tool := NewSetLocalModelTool(store)

	if _, err := tool.Execute(context.Background(), `{"id":"does-not-exist"}`, nil); err == nil {
		t.Error("expected error for unknown catalog id")
	}

	want, ok := llm.ChatModelByID("qwen2.5-7b")
	if !ok {
		t.Fatal("catalog must contain qwen2.5-7b")
	}
	if _, err := tool.Execute(context.Background(), `{"id":"qwen2.5-7b"}`, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Models.LocalChatHost.Enable || cfg.Models.LocalChatHost.GGUF.SHA256 != want.GGUF.SHA256 {
		t.Fatalf("config not updated to selected model: %+v", cfg.Models.LocalChatHost)
	}
}

func TestSetLocalModelTool_NilStore(t *testing.T) {
	if _, err := NewSetLocalModelTool(nil).Execute(context.Background(), `{"id":"qwen2.5-7b"}`, nil); err == nil {
		t.Error("expected error when store is unavailable")
	}
}
