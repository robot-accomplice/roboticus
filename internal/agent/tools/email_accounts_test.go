package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

// The account argument decides which mailbox a tool touches. A wrong pick moves,
// archives or sends from a mailbox the operator did not name, so each tool must
// route by the argument and refuse a name it does not know, rather than fall back
// to the primary account.
func TestMailToolsRouteByTheAccountArgument(t *testing.T) {
	primary, work := &fakeMailbox{archiveDest: "Archive"}, &fakeMailbox{archiveDest: "Archive"}
	accounts := map[string]Mailbox{"work": work}
	ctx := context.Background()

	for _, tool := range []Tool{
		&SearchMailTool{Mailbox: primary, Accounts: accounts},
		&ReadMailTool{Mailbox: primary, Accounts: accounts},
		&MoveMailTool{Mailbox: primary, Accounts: accounts},
		&ArchiveMailTool{Mailbox: primary, Accounts: accounts},
	} {
		*primary, *work = fakeMailbox{archiveDest: "Archive"}, fakeMailbox{archiveDest: "Archive"}
		if _, err := tool.Execute(ctx, `{"account": "work", "uid": 7, "destination": "Done", "subject": "x"}`, nil); err != nil {
			t.Fatalf("%s: %v", tool.Name(), err)
		}
		if work.gotUID != 7 && work.gotQuery.Subject != "x" {
			t.Errorf("%s with account work did not reach the work mailbox", tool.Name())
		}
		if primary.gotUID != 0 || primary.gotQuery.Subject != "" {
			t.Errorf("%s with account work touched the primary mailbox", tool.Name())
		}
		for _, args := range []string{`{"uid": 7, "destination": "Done", "subject": "x"}`, `{"account": "default", "uid": 7, "destination": "Done", "subject": "x"}`} {
			*primary, *work = fakeMailbox{archiveDest: "Archive"}, fakeMailbox{archiveDest: "Archive"}
			if _, err := tool.Execute(ctx, args, nil); err != nil {
				t.Fatalf("%s %s: %v", tool.Name(), args, err)
			}
			if work.gotUID != 0 || primary.gotUID != 7 && primary.gotQuery.Subject != "x" {
				t.Errorf("%s %s touched the work mailbox, want the primary", tool.Name(), args)
			}
		}
		_, err := tool.Execute(ctx, `{"account": "wrok", "uid": 7, "destination": "Done"}`, nil)
		if err == nil || !strings.Contains(err.Error(), `"wrok"`) || !strings.Contains(err.Error(), "default, work") {
			t.Errorf("%s with an unknown account: error = %v, want one naming it and listing default, work", tool.Name(), err)
		}
	}
}

// list_mail_folders and read_inbox take no message reference, so they need their own check.
func TestFolderAndInboxToolsRouteByTheAccountArgument(t *testing.T) {
	primary, work := &fakeMailbox{}, &fakeMailbox{folders: []mail.MailFolder{{Name: "WorkOnly"}}}
	res, err := (&ListMailFoldersTool{Mailbox: primary, Accounts: map[string]Mailbox{"work": work}}).
		Execute(context.Background(), `{"account": "work"}`, nil)
	if err != nil || !strings.Contains(res.Output, "WorkOnly") {
		t.Errorf("list_mail_folders account work = %v, %v; want the work folders", res, err)
	}

	pi, wi := &fakeInbox{}, &fakeInbox{}
	if _, err := (&EmailInboxTool{Reader: pi, Accounts: map[string]InboxReader{"work": wi}}).
		Execute(context.Background(), `{"account": "work"}`, nil); err != nil {
		t.Fatal(err)
	}
	if wi.gotLimit == 0 || pi.gotLimit != 0 {
		t.Error("read_inbox account work did not read only the work inbox")
	}
}

// A draft for the work account must land in the work Drafts folder, where the
// operator who owns that mailbox will look for it.
func TestDraftEmailRoutesByTheAccountArgument(t *testing.T) {
	primary, work := &fakeDrafter{}, &fakeDrafter{}
	_, err := (&DraftEmailTool{Drafter: primary, Accounts: map[string]MailDrafter{"work": work}}).Execute(context.Background(),
		`{"account": "work", "to": "zack@example.com", "subject": "s", "body": "b"}`, nil)
	if err != nil || work.calls != 1 || primary.calls != 0 {
		t.Errorf("err=%v work=%d primary=%d; want one draft in the work account only", err, work.calls, primary.calls)
	}
}

// The send ledger is one table for every account. If the key left out the account,
// the same text to the same person from the work account would be refused as a
// duplicate of the one the primary account already sent.
func TestSendEmailRoutesByAccountAndKeysTheLedgerPerAccount(t *testing.T) {
	primary, work := &scriptedSender{}, &scriptedSender{}
	tool := &SendEmailTool{Sender: primary, Accounts: map[string]MailSender{"work": work}, wait: noWait}
	tctx := &Context{SessionID: "s1"}
	if _, err := tool.Execute(context.Background(), sendArgs, tctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), `{"account": "work", "to": "zack@example.com", "subject": "Board pack", "body": "Attached."}`, tctx); err != nil {
		t.Fatal(err)
	}
	if len(primary.calls) != 1 || len(work.calls) != 1 {
		t.Fatalf("primary=%d work=%d sends; want one each", len(primary.calls), len(work.calls))
	}
	if primary.calls[0].IdempotencyKey == work.calls[0].IdempotencyKey {
		t.Errorf("both accounts share ledger key %q", work.calls[0].IdempotencyKey)
	}
	// Claims made before accounts existed must still match, or an upgrade would
	// let a retried primary send go out twice.
	legacy := sendEmailKeyPrefix + "s1:" + mail.PayloadHash("zack@example.com", "", "Board pack", "Attached.", "")
	if primary.calls[0].IdempotencyKey != legacy {
		t.Errorf("primary key = %q, want the pre-account key %q", primary.calls[0].IdempotencyKey, legacy)
	}
}
