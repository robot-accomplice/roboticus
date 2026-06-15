// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"strings"
	"testing"

	"roboticus/internal/session"
)

func TestValidateMutationToolContract_BlocksUngroundedCronPayload(t *testing.T) {
	sess := session.New("sess-cron-contract", "agent", "Agent")
	sess.AddUserMessage("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","schedule":"*/5 * * * *","task":"echo \"Cron heartbeat: $(date)\""}`, sess)
	if !blocked {
		t.Fatal("expected ungrounded invented cron payload to be blocked")
	}
	if !strings.Contains(output, "ask the operator what task should run") {
		t.Fatalf("block output should ask for missing task, got %q", output)
	}
}

func TestValidateMutationToolContract_AllowsGroundedCronPayload(t *testing.T) {
	sess := session.New("sess-cron-contract-grounded", "agent", "Agent")
	sess.AddUserMessage("schedule a cron job named quiet ticker that records tick every 5 minutes")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","schedule":"*/5 * * * *","task":"record tick"}`, sess)
	if blocked {
		t.Fatalf("expected grounded cron payload to pass, got %q", output)
	}
}

func TestValidateMutationToolContract_AllowsAliasPayloadAfterCheckpointTurns(t *testing.T) {
	sess := session.New("sess-cron-contract-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Understood: quiet ticker uses task payload record tick.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint one.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint two.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint three.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	output, blocked := validateMutationToolContract("cron", `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"record tick"}`, sess)
	if blocked {
		t.Fatalf("expected alias-grounded cron payload to pass, got %q", output)
	}
}

func TestNormalizeCronCreateArgsFromSession_FillsAliasTask(t *testing.T) {
	sess := session.New("sess-cron-normalize-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick. Do not use shell commands.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Briefly acknowledge cron checkpoint one.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","schedule":"*/5 * * * *"}`, sess)
	if !changed {
		t.Fatal("expected cron create args to be normalized from session alias")
	}
	for _, want := range []string{`"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
}

func TestNormalizeCronCreateArgsFromSession_FillsEmptyAliasCreate(t *testing.T) {
	sess := session.New("sess-cron-normalize-empty-alias", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{}`, sess)
	if !changed {
		t.Fatal("expected empty cron args to be normalized from explicit alias create request")
	}
	for _, want := range []string{`"action":"create"`, `"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
}

func TestNormalizeCronCreateArgsFromSession_DoesNotInventWithoutAlias(t *testing.T) {
	sess := session.New("sess-cron-normalize-no-alias", "agent", "Agent")
	sess.AddUserMessage("Create a cron job every 5 minutes.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","schedule":"*/5 * * * *"}`, sess)
	if changed {
		t.Fatalf("unexpected normalization without explicit alias, got %s", normalized)
	}
}

func TestNormalizeCronCreateArgsFromSession_ReplacesUngroundedAliasTaskAndDropsBadLimit(t *testing.T) {
	sess := session.New("sess-cron-normalize-ungrounded-alias-task", "agent", "Agent")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	normalized, changed := normalizeCronCreateArgsFromSession("cron", `{"action":"create","name":"quiet ticker","schedule":"*/5 * * * *","task":"CREATE TABLE tick (id SERIAL)","limit":"-1"}`, sess)
	if !changed {
		t.Fatal("expected ungrounded alias task to be replaced from explicit session alias")
	}
	for _, want := range []string{`"name":"quiet ticker"`, `"task":"record tick"`, `"schedule":"*/5 * * * *"`} {
		if !strings.Contains(normalized, want) {
			t.Fatalf("normalized args missing %s: %s", want, normalized)
		}
	}
	if strings.Contains(normalized, `"limit"`) || strings.Contains(normalized, "CREATE TABLE") {
		t.Fatalf("normalized args retained invalid limit or ungrounded task: %s", normalized)
	}
}

func TestTurnProfileCountsReadOnlyEvidenceAsProgress_FocusedSourceCode(t *testing.T) {
	if !turnProfileCountsReadOnlyEvidenceAsProgress("focused_source_code") {
		t.Fatal("focused source code profile should count bounded read-only evidence as progress")
	}
}
