package daemon

import (
	"context"
	"testing"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/mechanic"
)

// TestBuildMechanicWorkspaceJudgeFromConfig covers the CLI seam: a judge is built
// only when the route is LOCAL (hygiene classification runs on the local model,
// pinned there), and nil (degrade to mechanical-only) when there are no providers OR
// the route is a paid cloud provider. Hygiene work must never touch cloud (operator
// directive; the old gate was inverted and let the heartbeat hammer OpenRouter).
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

	// A LOCAL route builds the judge: hygiene classification runs on the local model,
	// pinned there (NoEscalate) so it can never escalate to a paid provider.
	localOnly := core.DefaultConfig()
	localOnly.Providers = map[string]core.ProviderConfig{"ollama": {URL: "http://localhost:11434", Format: "ollama", IsLocal: true}}
	localOnly.Models.Primary = "ollama/llama3.2"
	localOnly.Models.LocalChatHost = core.LocalChatHostConfig{}
	if j := BuildMechanicWorkspaceJudgeFromConfig(&localOnly, nil); j == nil {
		t.Error("a local route must yield a live judge (pinned local)")
	}

	// A non-local (cloud) route must NOT build the judge: hygiene work never routes to a
	// paid cloud provider. Degrade to mechanical-only instead.
	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{"openai": {URL: "https://api.openai.com", Format: "openai"}}
	cfg.Models.Primary = "openai/gpt-4o"
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{}
	if j := BuildMechanicWorkspaceJudgeFromConfig(&cfg, nil); j != nil {
		t.Error("a cloud route must NOT yield a judge: hygiene must never use cloud")
	}
}

// capturingJudgeLLM records the request and context an adapter issues, so a test can
// assert how the call is shaped.
type capturingJudgeLLM struct {
	req    *llm.Request
	caller string
}

func (c *capturingJudgeLLM) Complete(ctx context.Context, req *llm.Request) (*llm.Response, error) {
	c.req = req
	c.caller = core.LLMCallerFromCtx(ctx)
	return &llm.Response{Content: `{"classification":"working_file","confidence":0.5}`}, nil
}

// TestWorkspaceJudgePinsRequestLocalAndTagsCaller pins the operator directive at the
// request level: the hygiene classification call sets NoEscalate (no fallback fan-out,
// so it can never reach a paid cloud provider) on the pinned local model, and tags the
// caller so a failure is attributable by name instead of dumping a goroutine stack.
func TestWorkspaceJudgePinsRequestLocalAndTagsCaller(t *testing.T) {
	fake := &capturingJudgeLLM{}
	j := newMechanicWorkspaceJudge(fake, "ollama/llama3.2")
	if _, err := j.ClassifyFile(context.Background(), mechanic.FileEvidence{Name: "x.tmp"}); err != nil {
		t.Fatalf("ClassifyFile: %v", err)
	}
	if fake.req == nil {
		t.Fatal("no request captured")
	}
	if !fake.req.NoEscalate {
		t.Error("hygiene classification must set NoEscalate (never escalate to cloud)")
	}
	if fake.req.Model != "ollama/llama3.2" {
		t.Errorf("request model = %q, want the pinned local model", fake.req.Model)
	}
	if fake.caller != "mechanic_workspace_judge" {
		t.Errorf("caller tag = %q, want mechanic_workspace_judge (Rule 14)", fake.caller)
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

type failingJudgeLLM struct{ calls int }

func (f *failingJudgeLLM) Complete(context.Context, *llm.Request) (*llm.Response, error) {
	f.calls++
	return nil, context.DeadlineExceeded
}

// A judge call that failed judged nothing, so it must surface as an error and must not be cached.
// Before, a timeout returned (working file, nil): cachingWorkspaceJudge stored that as the file's
// verdict, and the workspace pass went on to the next file on the same failing route (recorded
// 2026-12-05: the judge timed out on Strata every 6s).
func TestWorkspaceJudge_LLMFailureIsAnErrorAndIsNotCached(t *testing.T) {
	fake := &failingJudgeLLM{}
	j := cachingWorkspaceJudge{inner: newMechanicWorkspaceJudge(fake, "strata/m"), cache: &workspaceJudgeVerdictCache{verdicts: map[string]mechanic.FileVerdict{}}}
	ev := mechanic.FileEvidence{Name: "x.tmp"}
	v, err := j.ClassifyFile(context.Background(), ev)
	if err == nil {
		t.Fatal("a failed judge call returned no error: the pass cannot tell it apart from a real verdict")
	}
	if v.Classification != mechanic.VerdictWorkingFile {
		t.Errorf("verdict on error = %q, want the fail-safe working file", v.Classification)
	}
	if _, err := j.ClassifyFile(context.Background(), ev); err == nil || fake.calls != 2 {
		t.Errorf("the failure was cached (calls=%d, err=%v): the file would never be judged in this process", fake.calls, err)
	}
}
