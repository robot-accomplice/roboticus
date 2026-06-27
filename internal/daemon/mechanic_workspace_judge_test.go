package daemon

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mechanic"
)

// TestBuildMechanicWorkspaceJudgeFromConfig covers the CLI seam: a judge is built
// when providers exist, and nil (degrade to mechanical-only) when they don't.
func TestBuildMechanicWorkspaceJudgeFromConfig(t *testing.T) {
	if j := BuildMechanicWorkspaceJudgeFromConfig(nil, nil); j != nil {
		t.Error("nil config must yield no judge")
	}

	bare := core.DefaultConfig()
	bare.Providers = nil
	bare.Models.LocalChatHost = core.LocalChatHostConfig{} // ensure no chat-host provider either
	if j := BuildMechanicWorkspaceJudgeFromConfig(&bare, nil); j != nil {
		t.Error("no providers must yield no judge (domain stays mechanical-only)")
	}

	// Local-only routing skips the judge: its bounded classify call can't be met by a
	// slow local model (a storm-suspect call), and ClassifyFile is fail-safe.
	localOnly := core.DefaultConfig()
	localOnly.Providers = map[string]core.ProviderConfig{"ollama": {URL: "http://localhost:11434", Format: "ollama", IsLocal: true}}
	localOnly.Models.Primary = "ollama/llama3.2"
	localOnly.Models.LocalChatHost = core.LocalChatHostConfig{}
	if j := BuildMechanicWorkspaceJudgeFromConfig(&localOnly, nil); j != nil {
		t.Error("local-only routing must skip the workspace judge")
	}

	// A non-local (cloud) provider gives a route that can meet the fast budget, so the
	// judge is built.
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{"openai": {URL: "https://api.openai.com", Format: "openai"}}
	cfg.Models.Primary = "openai/gpt-4o"
	if j := BuildMechanicWorkspaceJudgeFromConfig(&cfg, nil); j == nil {
		t.Error("a non-local provider must yield a live judge")
	}
}

// TestParseWorkspaceVerdict pins the fail-safe verdict parsing the judge depends on:
// only an explicit detritus verdict proposes; everything else keeps the file.
func TestParseWorkspaceVerdict(t *testing.T) {
	if v := parseWorkspaceVerdict(`{"classification":"detritus","confidence":0.9,"reason":"leftover"}`); v.Classification != mechanic.VerdictDetritus || v.Confidence != 0.9 {
		t.Errorf("detritus verdict mis-parsed: %+v", v)
	}
	if v := parseWorkspaceVerdict(`{"classification":"working_file","confidence":0.8}`); v.Classification != mechanic.VerdictWorkingFile {
		t.Errorf("working_file verdict mis-parsed: %+v", v)
	}
	if v := parseWorkspaceVerdict("here:\n```json\n{\"classification\":\"detritus\",\"confidence\":0.95}\n```"); v.Classification != mechanic.VerdictDetritus {
		t.Errorf("fenced/prose-wrapped verdict should still parse: %+v", v)
	}
	if v := parseWorkspaceVerdict("not json at all"); v.Classification != mechanic.VerdictWorkingFile {
		t.Errorf("malformed verdict must fail safe to working_file, got %+v", v)
	}
	if v := parseWorkspaceVerdict(`{"classification":"banana"}`); v.Classification != mechanic.VerdictWorkingFile {
		t.Errorf("unknown classification must fail safe to working_file, got %+v", v)
	}
}
