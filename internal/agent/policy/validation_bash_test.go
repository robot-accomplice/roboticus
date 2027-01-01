package policy

import (
	"testing"

	"roboticus/internal/core"
)

// On 2026-12-05 (turn 88e3aa87) the validation rule denied this bash command for "$(" and "; curl".
// The model writes the bash command itself, and the OS sandbox confines what it can write, so shell
// syntax in it is not an injection: it is the point of the tool. Command substitution and a chained
// fetch are ordinary shell. The model had to rewrite a working command to get past the rule.
const recordedFunchalBashArgs = `{"command":"cd .tmp 2>/dev/null || cd .; curl -s \"https://api.open-meteo.com/v1/forecast?latitude=32.6545&longitude=-16.9141&hourly=temperature_2m,relative_humidity_2m,precipitation,wind_speed_10m,wind_direction_10m&daily=temperature_2m_max,temperature_2m_min,precipitation_sum,precipitation_probability_max,weathercode&timezone=Atlantic/Madeira\" -o funchal.json; echo \"bytes: $(wc -c < funchal.json)\"; head -c 300 funchal.json"}`

func confinedBashEngine() *Engine {
	cfg := DefaultConfig()
	cfg.BashConfined = true
	return NewEngine(cfg)
}

func TestValidation_ConfinedBashCommandMayUseShellSyntax(t *testing.T) {
	pe := confinedBashEngine()
	result := pe.Evaluate(&ToolCallRequest{
		ToolName:  "bash",
		Arguments: recordedFunchalBashArgs,
		Authority: core.AuthorityOperator,
	})
	if result.Denied() {
		t.Fatalf("the recorded bash command was denied by %s: %s", result.Rule, result.Reason)
	}
}

// A tool that is not a shell does not expect shell syntax in its arguments. There, "$(" can only be
// an attempt to reach a shell that the tool runs underneath, so the rule still denies it.
func TestValidation_NonShellToolStillDeniesShellSyntax(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	result := pe.Evaluate(&ToolCallRequest{
		ToolName:  "http_fetch",
		Arguments: `{"url":"https://example.test/$(whoami)"}`,
		Authority: core.AuthorityOperator,
	})
	if !result.Denied() || result.Rule != "validation" {
		t.Fatalf("shell syntax in a non-shell tool argument must be denied by validation, got %+v", result)
	}
}

// The exemption covers shell syntax only. A path that climbs out of its folder is still denied for
// bash: the sandbox confines writes, not reads.
func TestValidation_BashCommandStillDeniesTraversal(t *testing.T) {
	pe := confinedBashEngine()
	result := pe.Evaluate(&ToolCallRequest{
		ToolName:  "bash",
		Arguments: `{"command":"../../etc/passwd"}`,
		Authority: core.AuthorityOperator,
	})
	if !result.Denied() {
		t.Fatal("a traversal path in a bash command must still be denied")
	}
}

// The exemption rests on the sandbox. With sandbox.confine_bash = false nothing confines the
// command, so it gets the full check, as before.
func TestValidation_UnconfinedBashCommandStillDeniesShellSyntax(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	result := pe.Evaluate(&ToolCallRequest{
		ToolName:  "bash",
		Arguments: recordedFunchalBashArgs,
		Authority: core.AuthorityOperator,
	})
	if !result.Denied() || result.Rule != "validation" {
		t.Fatalf("an unconfined bash command with shell syntax must be denied by validation, got %+v", result)
	}
}
