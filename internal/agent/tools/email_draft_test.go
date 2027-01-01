package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

type fakeDrafter struct {
	calls  int
	to     string
	result mail.DraftResult
	err    error
}

func (f *fakeDrafter) SaveDraft(_ context.Context, to, _, _ string) (mail.DraftResult, error) {
	f.calls++
	f.to = to
	return f.result, f.err
}

// The output must tell the agent where the draft is, so it can tell the
// operator where to review it, and must not claim the email was sent.
func TestDraftEmailReportsTheFolderAndDoesNotClaimASend(t *testing.T) {
	fake := &fakeDrafter{result: mail.DraftResult{Folder: "[Gmail]/Drafts", UID: 12}}
	res, err := (&DraftEmailTool{Drafter: fake}).Execute(context.Background(),
		`{"to":"Zack <zack@example.com>","subject":"Board pack","body":"Attached."}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.to != "zack@example.com" {
		t.Fatalf("drafter got to = %q, want the bare address", fake.to)
	}
	if !strings.Contains(res.Output, "[Gmail]/Drafts") || strings.Contains(strings.ToLower(res.Output), "sent") {
		t.Fatalf("output %q must name the folder and must not say sent", res.Output)
	}
}

func TestDraftEmailRefusesAnInvalidRecipient(t *testing.T) {
	fake := &fakeDrafter{}
	for _, to := range []string{"", "not an address", "a@b.com, c@d.com"} {
		if _, err := (&DraftEmailTool{Drafter: fake}).Execute(context.Background(),
			`{"to":"`+to+`","subject":"s","body":"b"}`, nil); err == nil {
			t.Errorf("to %q: no error", to)
		}
	}
	if fake.calls != 0 {
		t.Fatalf("saved %d drafts for invalid recipients, want none", fake.calls)
	}
}

func TestDraftEmailSurfacesTheMailboxError(t *testing.T) {
	fake := &fakeDrafter{err: errors.New(`no folder is marked \Drafts`)}
	_, err := (&DraftEmailTool{Drafter: fake}).Execute(context.Background(),
		`{"to":"zack@example.com","subject":"s","body":"b"}`, nil)
	if err == nil || !strings.Contains(err.Error(), `\Drafts`) {
		t.Fatalf("err = %v, want the mailbox error", err)
	}
}
