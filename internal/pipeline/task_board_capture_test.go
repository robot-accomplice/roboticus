package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestTurnWorkProductOutcome proves the capture classifies a turn: a SUCCESSFUL
// work-product op is delivered (-> Done, with proof); a FAILED one is attempted
// but not delivered (-> Failed); a read-only lookup or greeting is not a work
// product at all; and a prior turn's op does not leak into a later read-only turn.
func TestTurnWorkProductOutcome(t *testing.T) {
	t.Run("delivered_op_is_done_with_proof", func(t *testing.T) {
		s := NewSession("s1", "a1", "Bot")
		s.AddUserMessage("save these notes to a file")
		s.AddToolResult("c1", "write_file", `{"path":"notes.md","status":"ok"}`, false)
		s.AddAssistantMessage("Saved your notes to notes.md.", nil)
		o := turnWorkProductOutcome(s)
		if !o.attempted || !o.delivered {
			t.Errorf("a successful write_file should be attempted+delivered, got %+v", o)
		}
		if o.proof == "" {
			t.Error("a delivered op must carry proof (the tool output) for the Done task")
		}
	})

	t.Run("failed_op_is_attempted_not_delivered", func(t *testing.T) {
		s := NewSession("s2", "a1", "Bot")
		s.AddUserMessage("write the report")
		s.AddToolResult("c1", "write_file", "permission denied", true) // -> "Error: permission denied"
		s.AddAssistantMessage("We couldn't complete the requested file write — nothing has been confirmed as written.", nil)
		o := turnWorkProductOutcome(s)
		if !o.attempted {
			t.Error("a failed write_file is still a work-product attempt")
		}
		if o.delivered {
			t.Error("a failed (Error:) op must NOT count as delivered — the task is Failed, not Done")
		}
	})

	t.Run("read_only_op_not_attempted", func(t *testing.T) {
		s := NewSession("s3", "a1", "Bot")
		s.AddUserMessage("what's in my notes file?")
		s.AddToolResult("c1", "read_file", "notes content here", false)
		s.AddAssistantMessage("Your notes say: ...", nil)
		if turnWorkProductOutcome(s).attempted {
			t.Error("a read-only lookup reported back is a message to the operator, not a work product")
		}
	})

	t.Run("greeting_no_tools_not_attempted", func(t *testing.T) {
		s := NewSession("s4", "a1", "Bot")
		s.AddUserMessage("hey there")
		s.AddAssistantMessage("Hello! How can I help?", nil)
		if turnWorkProductOutcome(s).attempted {
			t.Error("a greeting with no tool ops must not capture a work-output task")
		}
	})

	t.Run("prior_turn_work_product_does_not_leak", func(t *testing.T) {
		s := NewSession("s5", "a1", "Bot")
		s.AddUserMessage("write the report")
		s.AddToolResult("c1", "write_file", `{"path":"report.md","status":"ok"}`, false)
		s.AddAssistantMessage("Report written.", nil)
		// new turn — read-only only
		s.AddUserMessage("now just read it back to me")
		s.AddToolResult("c2", "read_file", "report content", false)
		s.AddAssistantMessage("Here is the report: ...", nil)
		if turnWorkProductOutcome(s).attempted {
			t.Error("a prior-turn work-product op must not trigger capture on a later read-only turn")
		}
	})

	t.Run("read_only_bash_diagnostic_is_not_work_product", func(t *testing.T) {
		s := NewSession("s6", "a1", "Bot")
		s.AddUserMessage("is rustormy installed?")
		s.AddAssistantMessage("", []llm.ToolCall{{
			ID:       "c-bash-ro",
			Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"command -v rustormy"}`},
		}})
		s.AddToolResult("c-bash-ro", "bash", "", false)
		s.AddAssistantMessage("rustormy is not installed.", nil)
		if turnWorkProductOutcome(s).attempted {
			t.Error("read-only diagnostic bash (`command -v rustormy`) must NOT capture a work-output task (KOP-64)")
		}
	})

	t.Run("mutating_bash_command_is_work_product", func(t *testing.T) {
		s := NewSession("s7", "a1", "Bot")
		s.AddUserMessage("generate the build output")
		s.AddAssistantMessage("", []llm.ToolCall{{
			ID:       "c-bash-mut",
			Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo ok > out.txt"}`},
		}})
		s.AddToolResult("c-bash-mut", "bash", "ok", false)
		s.AddAssistantMessage("Wrote out.txt.", nil)
		o := turnWorkProductOutcome(s)
		if !o.attempted || !o.delivered {
			t.Errorf("mutating bash command must count as a work product, got %+v", o)
		}
	})

	t.Run("chat_only_delegation_is_not_work_product", func(t *testing.T) {
		s := NewSession("s8", "a1", "Bot")
		s.AddUserMessage("what is the weather in Geneva?")
		s.AddToolResult("c-del", "orchestrate-subagents", `{"workflow":"started"}`, false)
		s.AddAssistantMessage("Sunny, 22C.", nil)
		if turnWorkProductOutcome(s).attempted {
			t.Error("orchestrate-subagents alone (no subtask work product) must NOT capture a task (KOP-64)")
		}
	})
}

// TestDelegationProducedWorkProduct proves the completion gate enforces the
// operator data-contract for delegations: a delegation whose subtasks ran a real
// work-product op (file write, deploy) counts as a task; a delegation whose only
// output is a chat answer (the orchestrate-subagents call itself plus a text
// reply) does NOT — so the chat-only "Delegated workflow" board pollution stops.
func TestDelegationProducedWorkProduct(t *testing.T) {
	t.Run("subtask_work_product_is_a_task", func(t *testing.T) {
		s := NewSession("d1", "a1", "Bot")
		s.AddUserMessage("decompose and deploy: write the rollout config")
		// The delegation act itself runs orchestrate-subagents...
		s.AddToolResult("c1", "orchestrate-subagents", `{"workflow":"started"}`, false)
		// ...and a subtask actually writes a file (a real work product).
		s.AddToolResult("c2", "write_file", `{"path":"tmp/rollout-config.json","status":"ok"}`, false)
		s.AddAssistantMessage("Rollout config written.", nil)
		if !delegationProducedWorkProduct(s) {
			t.Error("a delegation with a successful subtask write_file must count as a work product")
		}
	})

	t.Run("chat_only_delegation_is_not_a_task", func(t *testing.T) {
		s := NewSession("d2", "a1", "Bot")
		s.AddUserMessage("what's the weather in Geneva?")
		// Only the delegation act ran; the subtask just answered with text.
		s.AddToolResult("c1", "orchestrate-subagents", `{"workflow":"started"}`, false)
		s.AddAssistantMessage("Current conditions in Geneva: sunny, 22C.", nil)
		if delegationProducedWorkProduct(s) {
			t.Error("orchestrate-subagents alone (chat-only result) must NOT count as a work product (circular)")
		}
	})

	t.Run("failed_subtask_op_is_not_a_work_product", func(t *testing.T) {
		s := NewSession("d3", "a1", "Bot")
		s.AddUserMessage("deploy the service")
		s.AddToolResult("c1", "orchestrate-subagents", `{"workflow":"started"}`, false)
		s.AddToolResult("c2", "write_file", "permission denied", true) // -> "Error: ..."
		s.AddAssistantMessage("The deploy could not be completed.", nil)
		if delegationProducedWorkProduct(s) {
			t.Error("a failed (Error:) subtask op must not count as a delivered work product")
		}
	})

	t.Run("prior_turn_subtask_op_does_not_leak", func(t *testing.T) {
		s := NewSession("d4", "a1", "Bot")
		s.AddUserMessage("write the config")
		s.AddToolResult("c1", "orchestrate-subagents", `{"workflow":"started"}`, false)
		s.AddToolResult("c2", "write_file", `{"path":"cfg.json","status":"ok"}`, false)
		s.AddAssistantMessage("Config written.", nil)
		// New chat-only delegation turn.
		s.AddUserMessage("now tell me who Jon is")
		s.AddToolResult("c3", "orchestrate-subagents", `{"workflow":"started"}`, false)
		s.AddAssistantMessage("Jon is a developer in Geneva.", nil)
		if delegationProducedWorkProduct(s) {
			t.Error("a prior turn's subtask work product must not leak into a later chat-only delegation turn")
		}
	})
}

// TestDeriveTaskTitleAndDescription_TitleIsRequestNotOutcome proves the title is
// the TASK (the user's request) and never the outcome — it must be identical for
// a delivered and a failed turn of the same request; the description carries the
// result.
func TestDeriveTaskTitleAndDescription_TitleIsRequestNotOutcome(t *testing.T) {
	const req = "Write the quarterly report to report.md"

	sDone := NewSession("s1", "a1", "Bot")
	sDone.AddUserMessage(req)
	sDone.AddToolResult("c1", "write_file", `{"path":"report.md"}`, false)
	sDone.AddAssistantMessage("Done — wrote report.md with the revenue tables.", nil)
	titleDone, desc := deriveTaskTitleAndDescription(sDone, "Done — wrote report.md with the revenue tables.")
	if titleDone != req {
		t.Errorf("title must be the task (user request), got %q", titleDone)
	}
	if !strings.Contains(desc, "report.md") {
		t.Errorf("description should carry the result, got %q", desc)
	}

	// Same request, FAILED outcome — the title must be UNCHANGED (status carries
	// the outcome, the title never does).
	sFail := NewSession("s2", "a1", "Bot")
	sFail.AddUserMessage(req)
	sFail.AddToolResult("c1", "write_file", "permission denied", true)
	sFail.AddAssistantMessage("We couldn't complete the requested file write — nothing confirmed.", nil)
	titleFail, _ := deriveTaskTitleAndDescription(sFail, "We couldn't complete the requested file write — nothing confirmed.")
	if titleFail != req {
		t.Errorf("title must NOT change with the outcome, got %q", titleFail)
	}

	// JSON-wrapped request (the soak's {\"task\":...} format) unwraps to the ask.
	sJSON := NewSession("s3", "a1", "Bot")
	sJSON.AddUserMessage(`{"task":"record the tick","extra":"ignore"}`)
	if got := taskRequestTitle(sJSON); got != "record the tick" {
		t.Errorf("JSON-wrapped request should unwrap to the task, got %q", got)
	}
}
