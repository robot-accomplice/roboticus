package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/appstate"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// pmOutboundTools are the project manager's outbound tools (KOP-369). Each one acts on a person
// outside the machine, so each must stop for an approval. The list mirrors the gated_tools of
// project-manager/config-overrides.toml in the kopos-apps repository, which this repository
// cannot read. A name added there must be added here.
var pmOutboundTools = []string{
	"send_email",
	"slack_post_message",
	"calendar_create_event",
	"calendar_update_event",
	"calendar_cancel_event",
}

// pmOverrides is the [approvals] block of the project manager package, copied verbatim.
const pmOverrides = `
[approvals]
enabled = true
gated_tools = [
    "send_email",
    "slack_post_message",
    "calendar_create_event",
    "calendar_update_event",
    "calendar_cancel_event",
]
`

const pmFixtureManifest = `
[package]
name = "project-manager"
version = "0.1.0"
description = "fixture pm"
[profile]
agent_name = "Fixture PM"
agent_id = "fixture-pm"
default_theme = "fixture-theme"
`

// installPMApprovals installs a package carrying the PM's approvals block and returns the config
// the install wrote. The test drives the real installer rather than a hand-built config, so a
// change that drops the override from the profile fails here.
func installPMApprovals(t *testing.T) core.Config {
	t.Helper()
	src := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.toml", pmFixtureManifest)
	write("config-overrides.toml", pmOverrides)
	if err := os.MkdirAll(filepath.Join(src, "themes"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("themes", "fixture-theme.json"), `{"name":"fixture-theme"}`)

	res, err := appstate.InstallFromDir(context.Background(), appstate.InstallOptions{
		SourceDir: src, ProfilesRoot: filepath.Join(t.TempDir(), "profiles")})
	if err != nil {
		t.Fatalf("install the pm package: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(res.ConfigPath)
	if err != nil {
		t.Fatalf("load the installed profile config: %v", err)
	}
	return cfg
}

// TestPMOutboundTools_StopAndWaitForApproval is KOP-369 items 2 and 3. It installs the PM package,
// calls each outbound tool, and proves the call waits instead of running.
//
// The third assertion is the one that matters most. tool_call_gated is what the loop records when a
// gated tool runs ANYWAY because approvals.enabled is false. The tool still runs, and the only trace
// is a warning in the audit log. If the PM package ever ships approvals.enabled = false, every send
// below would succeed and this event would be the only sign, so its absence is the proof that the
// gate enforced rather than warned.
func TestPMOutboundTools_StopAndWaitForApproval(t *testing.T) {
	cfg := installPMApprovals(t)
	if !cfg.Approvals.Enabled {
		t.Fatal("the installed profile has approvals off, so every gated tool would run with a warning")
	}
	for _, name := range pmOutboundTools {
		if !containsString(cfg.Approvals.GatedTools, name) {
			t.Fatalf("%s is not gated in the installed profile: %v", name, cfg.Approvals.GatedTools)
		}
	}

	for _, name := range pmOutboundTools {
		t.Run(name, func(t *testing.T) {
			tool := &namedTestTool{name: name, output: "sent"}
			reg := NewToolRegistry()
			reg.Register(tool)
			approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
				Enabled:    cfg.Approvals.Enabled,
				Async:      true,
				GatedTools: cfg.Approvals.GatedTools,
			})
			loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
				LLM: &mockCompleter{responses: []*llm.Response{{Content: "acting", ToolCalls: []llm.ToolCall{{
					ID: "call-" + name, Type: "function",
					Function: llm.ToolCallFunc{Name: name, Arguments: `{}`},
				}}}}},
				Tools:     reg,
				Approvals: approvals,
				Context:   NewContextBuilder(DefaultContextConfig()),
			})

			sess := NewSession("sess-"+name, "agent-1", "Fixture PM")
			sess.AddUserMessage("do the outbound action")
			obs := &recordingObserver{}
			ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-"+name), obs)

			if _, err := loop.Run(ctx, sess); !errors.Is(err, ErrTurnSuspended) {
				t.Fatalf("expected the turn to suspend for approval, got %v", err)
			}
			if tool.calls != 0 {
				t.Errorf("%s ran %d times before an approval", name, tool.calls)
			}
			if !hasEvent(obs, "tool_call_suspended_for_approval") {
				t.Errorf("no tool_call_suspended_for_approval event: %+v", obs.events)
			}
			if hasEvent(obs, "tool_call_gated") {
				t.Errorf("tool_call_gated recorded: the call ran with a warning instead of waiting")
			}
		})
	}
}

func hasEvent(obs *recordingObserver, name string) bool {
	for _, ev := range obs.events {
		if ev.eventType == name {
			return true
		}
	}
	return false
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
