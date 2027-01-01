package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

type fakeMailbox struct {
	gotQuery           mail.SearchQuery
	gotFolder, gotDest string
	gotUID             int
	found              []mail.MailSummary
	item               mail.MailItem
	folders            []mail.MailFolder
	archiveDest        string
}

func (f *fakeMailbox) SearchMail(_ context.Context, q mail.SearchQuery) ([]mail.MailSummary, error) {
	f.gotQuery = q
	return f.found, nil
}

func (f *fakeMailbox) ReadMail(_ context.Context, folder string, uid int) (mail.MailItem, error) {
	f.gotFolder, f.gotUID = folder, uid
	return f.item, nil
}

func (f *fakeMailbox) MoveMail(_ context.Context, folder string, uid int, dest string) error {
	f.gotFolder, f.gotUID, f.gotDest = folder, uid, dest
	return nil
}

func (f *fakeMailbox) ArchiveMail(_ context.Context, folder string, uid int) (string, error) {
	f.gotFolder, f.gotUID = folder, uid
	return f.archiveDest, nil
}

func (f *fakeMailbox) ListFolders(context.Context) ([]mail.MailFolder, error) {
	return f.folders, nil
}

// The agent acts on a message by the UID that search_mail prints. Without the
// UID in the output, read_mail and move_mail have nothing to act on.
func TestSearchMailPrintsTheUIDAndCapsTheLimit(t *testing.T) {
	fake := &fakeMailbox{found: []mail.MailSummary{{UID: 42, From: "zack@example.com", Subject: "Budget", Date: "Mon, 16 Nov 2026"}}}
	tool := &SearchMailTool{Mailbox: fake}

	res, err := tool.Execute(context.Background(), `{"folder":"Projects","from":"zack","limit":9999}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.gotQuery.Folder != "Projects" || fake.gotQuery.From != "zack" {
		t.Fatalf("query = %+v, want folder Projects and from zack", fake.gotQuery)
	}
	if fake.gotQuery.Limit != mail.MaxSearchLimit {
		t.Fatalf("limit = %d, want the cap %d", fake.gotQuery.Limit, mail.MaxSearchLimit)
	}
	for _, want := range []string{"uid 42", "zack@example.com", "Budget"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("output lacks %q:\n%s", want, res.Output)
		}
	}
}

func TestReadMailNeedsAUID(t *testing.T) {
	tool := &ReadMailTool{Mailbox: &fakeMailbox{}}
	if _, err := tool.Execute(context.Background(), `{"folder":"INBOX"}`, nil); err == nil || !strings.Contains(err.Error(), "uid") {
		t.Fatalf("read_mail with no uid: err = %v, want an error that names uid", err)
	}
}

func TestReadMailShowsTheBody(t *testing.T) {
	fake := &fakeMailbox{item: mail.MailItem{UID: 7, Folder: "INBOX", From: "ana@example.com", Subject: "Travel", Body: "Flights are booked."}}
	res, err := (&ReadMailTool{Mailbox: fake}).Execute(context.Background(), `{"uid":7}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.gotUID != 7 || fake.gotFolder != "" {
		t.Fatalf("read uid %d in %q, want uid 7 in the default folder", fake.gotUID, fake.gotFolder)
	}
	if !strings.Contains(res.Output, "Flights are booked.") {
		t.Fatalf("output lacks the body:\n%s", res.Output)
	}
}

// A move with no destination must fail before it reaches the server: an empty
// name is not a folder the operator chose.
func TestMoveMailNeedsADestination(t *testing.T) {
	fake := &fakeMailbox{}
	if _, err := (&MoveMailTool{Mailbox: fake}).Execute(context.Background(), `{"uid":7}`, nil); err == nil {
		t.Fatal("move_mail with no destination succeeded")
	}
	if fake.gotUID != 0 {
		t.Fatal("move_mail with no destination reached the mailbox")
	}
}

func TestArchiveMailReportsTheDestination(t *testing.T) {
	fake := &fakeMailbox{archiveDest: "All Mail Archive"}
	res, err := (&ArchiveMailTool{Mailbox: fake}).Execute(context.Background(), `{"uid":7,"folder":"INBOX"}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "All Mail Archive") {
		t.Fatalf("output %q does not name the archive folder", res.Output)
	}
}

func TestListMailFoldersShowsSpecialUse(t *testing.T) {
	fake := &fakeMailbox{folders: []mail.MailFolder{{Name: "INBOX"}, {Name: "Archive", SpecialUse: `\Archive`}}}
	res, err := (&ListMailFoldersTool{Mailbox: fake}).Execute(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, `Archive (\Archive)`) {
		t.Fatalf("output lacks the special use:\n%s", res.Output)
	}
}

// Reads only inspect the mailbox. Moves change where the operator finds mail,
// so they need the approval gate (RiskDangerous) and must not count as safe to
// replay or as inspection on read-only surfaces.
func TestMailboxToolRiskAndSemantics(t *testing.T) {
	reads := []Tool{&SearchMailTool{}, &ReadMailTool{}, &ListMailFoldersTool{}}
	writes := []Tool{&MoveMailTool{}, &ArchiveMailTool{}, &DraftEmailTool{}}
	for _, tool := range reads {
		if tool.Risk() != RiskCaution {
			t.Errorf("%s risk = %v, want RiskCaution", tool.Name(), tool.Risk())
		}
		if got := OperationClassForName(tool.Name()); got != OperationInspection {
			t.Errorf("%s class = %v, want inspection", tool.Name(), got)
		}
	}
	for _, tool := range writes {
		if tool.Risk() != RiskDangerous {
			t.Errorf("%s risk = %v, want RiskDangerous", tool.Name(), tool.Risk())
		}
		if got := OperationClassForName(tool.Name()); got != OperationDataWrite {
			t.Errorf("%s class = %v, want data_write", tool.Name(), got)
		}
	}
}

// Every line list_mail_folders prints must name a folder the mail service can open, because the
// agent copies the line as the folder argument (turn 6058e2da: `Drafts (\Drafts)` refused by IMAP).
// This ties the printed form to mail.FolderName, so a change to either one breaks here.
func TestListedFolderLinesResolveToTheirNames(t *testing.T) {
	folders := []mail.MailFolder{
		{Name: "INBOX"}, {Name: "Drafts", SpecialUse: `\Drafts`}, {Name: "Sent", SpecialUse: `\Sent`},
		{Name: "All Mail", SpecialUse: `\All`}, {Name: "Labels/Review Later"},
	}
	res, err := (&ListMailFoldersTool{Mailbox: &fakeMailbox{folders: folders}}).Execute(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var printed []string
	for _, line := range strings.Split(res.Output, "\n") {
		if rest, ok := strings.CutPrefix(line, "- "); ok {
			printed = append(printed, rest)
		}
	}
	if len(printed) != len(folders) {
		t.Fatalf("printed %d folder lines, want %d:\n%s", len(printed), len(folders), res.Output)
	}
	for i, line := range printed {
		if got := mail.FolderName(line); got != folders[i].Name {
			t.Errorf("printed %q resolves to %q, want %q", line, got, folders[i].Name)
		}
	}
}
