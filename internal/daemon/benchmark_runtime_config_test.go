package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// A bench run gives the model an isolated workspace and the policy must allow the model's
// own absolute paths in it. Without the workspace in the policy config, the default
// workspace_only security denied every absolute write in the scratch dir (recorded on
// vince: "absolute path ... not in allowed paths (workspace_only mode)"), and the bench
// scored that refusal as the model's failure.
func TestBenchmarkPolicyConfig_AllowsModelWorkspace(t *testing.T) {
	cfg := core.DefaultConfig()
	if !cfg.Security.IsWorkspaceConfined() {
		t.Fatal("premise: default security must be workspace_only, or this test proves nothing")
	}
	ws := t.TempDir()
	engine := policy.NewEngine(benchmarkPolicyConfig(&cfg, ws))
	args, _ := json.Marshal(map[string]string{"path": filepath.Join(ws, "my_functions.go"), "content": "package x"})
	got := engine.Evaluate(&policy.ToolCallRequest{ToolName: "write_file", Arguments: string(args), Authority: core.AuthorityOperator})
	if got.Rule == "path_protection" {
		t.Fatalf("bench policy denied a write inside the model workspace: %+v", got)
	}
}

// WHY. A query vector is compared only with stored vectors of the same embedding_version
// (KOP-417). The daemon tags stored vectors with the sidecar GGUF token; a client without it
// matched none of them, so the cosine reorder and any vector leg never ran (live copy 2026-12-09).
func TestBenchmarkEmbeddingClient_VersionMatchesTheDaemonsStoredVectors(t *testing.T) {
	cfg := &core.Config{}
	if llm.EffectiveEmbeddingEngine(cfg) != llm.EngineBundled {
		t.Skip("default engine is not bundled")
	}
	want := llm.SidecarRuntimeToken(llm.BundledNomicGGUF)
	if got := benchmarkEmbeddingClient(cfg).CurrentEmbeddingVersion(); !strings.HasSuffix(got, "|"+want) {
		t.Fatalf("want a version ending in %q, got %q", want, got)
	}
}
