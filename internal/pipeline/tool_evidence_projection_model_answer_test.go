package pipeline

import (
	"context"
	"testing"

	"kopos/internal/llm"
	"kopos/internal/pipeline/guards"
)

// TestToolEvidenceProjections_KeepGroundedModelAnswer replays loyd turn 1
// (2026-11-18, build ea-1aa30c6f-kop402). The model read the one draft in
// [Gmail]/Drafts and answered correctly. The old inspection-listing projection
// matched "contents" in the prompt, split the mail tool output into lines, saw
// no line quoted in the answer, and replaced the answer with a list of raw
// tool lines ("9 folder(s):", "Drafts, newest first:"). The user got tool
// output instead of the draft.
//
// The harness must not replace a model answer because the answer does not
// quote tool output lines. Whether the answer is grounded is the guards'
// question, not a rewrite.
func TestToolEvidenceProjections_KeepGroundedModelAnswer(t *testing.T) {
	sess := NewSession("s1", "agent1", "Duncan")
	sess.AddUserMessage("Please share the contents of any draft messages you have in your email account")
	results := []struct{ id, tool, out string }{
		{"c1", "list_mail_folders", "9 folder(s):\n- INBOX\n- [Gmail]\n- [Gmail]/All Mail (\\All)\n- [Gmail]/Drafts (\\Drafts)\n- [Gmail]/Important\n- [Gmail]/Sent Mail (\\Sent)\n- [Gmail]/Spam (\\Junk)\n- [Gmail]/Starred (\\Flagged)\n- [Gmail]/Trash (\\Trash)"},
		{"c2", "search_mail", "1 message(s) in [Gmail]/Drafts, newest first:\n- uid 1 | Wed, 18 Nov 2026 09:55:18 +0000 | From: duncan@outrider.ae | Subject: EA setup instructions"},
		{"c3", "read_mail", "Folder: [Gmail]/Drafts\nUID: 1\nFrom: duncan@outrider.ae\nTo: zack@outrider.ae\nSubject: EA setup instructions\n\nHi Zack,\n\nHere are the setup steps for the EA."},
	}
	for _, r := range results {
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: r.id, Function: llm.ToolCallFunc{Name: r.tool}}})
		sess.AddToolResult(r.id, r.tool, r.out, false)
	}

	answer := "I found **1 draft** in `[Gmail]/Drafts`:\n\n- **To:** zack@outrider.ae\n- **Subject:** EA setup instructions\n\nHi Zack,\n\nHere are the setup steps for the EA."
	result := answer
	p := &Pipeline{}
	p.applyAllToolEvidenceProjections(context.Background(), sess, nil, &GuardRetryRun{}, &result, &guards.ApplyResult{}, nil)

	if result != answer {
		t.Fatalf("the model's grounded answer was replaced by a projection:\n got: %q\nwant: %q", result, answer)
	}
}

// TestToolEvidenceProjections_KeepModelAnswerAfterCronList replays a live turn (2026-12-08). The
// user asked to be messaged only on a hit; the model listed the jobs, changed one, and answered.
// The scheduler-inventory projection did not find the job name in the answer, so it appended
// "Observed cron inventory: ... Compare the task payloads above ...", an instruction meant for
// the model, to the user's reply. The model writes the reply; the harness must not add to it.
func TestToolEvidenceProjections_KeepModelAnswerAfterCronList(t *testing.T) {
	sess := NewSession("s1", "agent1", "Agent")
	sess.AddUserMessage("Sounds good but only message me if something new appears")
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "cron"}}})
	sess.AddToolResult("c1", "cron", `[{"id":"j1","name":"invoice-watch","schedule":"*/10 * * * *","enabled":true,"task":"check mail for invoices"}]`, false)

	answer := "Done. It checks hourly now and messages you only when something new arrives."
	result := answer
	p := &Pipeline{}
	p.applyAllToolEvidenceProjections(context.Background(), sess, nil, &GuardRetryRun{}, &result, &guards.ApplyResult{}, nil)

	if result != answer {
		t.Fatalf("the harness changed the model's reply:\n got: %q\nwant: %q", result, answer)
	}
}
