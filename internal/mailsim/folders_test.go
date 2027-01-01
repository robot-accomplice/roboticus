package mailsim

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

// The agent finds a message with search_mail and acts on it by UID. The UID
// must name the same message after another message leaves the folder: a
// sequence number would shift, and the agent would read or move the wrong mail.
func TestReadByUIDSurvivesAMoveOutOfTheFolder(t *testing.T) {
	mb := NewMailbox()
	first := mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	second := mb.Inject("ana@example.com", "Travel", "Flights are booked.")
	if err := mb.AddFolder("Projects", ""); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, []string{"zack@example.com", "ana@example.com"})
	ctx := context.Background()

	if err := svc.MoveMail(ctx, "INBOX", first, "Projects"); err != nil {
		t.Fatalf("MoveMail: %v", err)
	}
	item, err := svc.ReadMail(ctx, "INBOX", second)
	if err != nil {
		t.Fatalf("ReadMail: %v", err)
	}
	if item.Subject != "Travel" || !strings.Contains(item.Body, "Flights are booked.") {
		t.Fatalf("ReadMail(INBOX, %d) = %q / %q, want the Travel message", second, item.Subject, item.Body)
	}
	moved := mb.FolderMessages("Projects")
	if len(moved) != 1 || moved[0].Subject != "Budget" {
		t.Fatalf("Projects holds %+v, want the Budget message", moved)
	}
}

// Read and search are inspections. They must not mark mail as seen, or the next
// poll would skip a message the operator has not yet had delivered.
func TestSearchAndReadLeaveTheMessageUnseen(t *testing.T) {
	mb := NewMailbox()
	uid := mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	mb.Inject("ana@example.com", "Travel", "Flights are booked.")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})
	ctx := context.Background()

	found, err := svc.SearchMail(ctx, mail.SearchQuery{From: "zack@example.com"})
	if err != nil {
		t.Fatalf("SearchMail: %v", err)
	}
	if len(found) != 1 || found[0].UID != uid || found[0].Subject != "Budget" {
		t.Fatalf("SearchMail(from zack) = %+v, want only the Budget message", found)
	}
	if _, err := svc.ReadMail(ctx, "INBOX", uid); err != nil {
		t.Fatalf("ReadMail: %v", err)
	}
	if got := mb.Search(true); len(got) != 2 {
		t.Fatalf("unseen after search and read = %v, want both messages still unseen", got)
	}
}

func TestArchiveMovesToTheSpecialUseArchiveFolder(t *testing.T) {
	mb := NewMailbox()
	uid := mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	if err := mb.AddFolder("All Mail Archive", `\Archive`); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	dest, err := svc.ArchiveMail(context.Background(), "INBOX", uid)
	if err != nil {
		t.Fatalf("ArchiveMail: %v", err)
	}
	if dest != "All Mail Archive" {
		t.Errorf("archive folder = %q, want the folder LIST marks \\Archive", dest)
	}
	if got := mb.FolderMessages("All Mail Archive"); len(got) != 1 {
		t.Fatalf("archive holds %d messages, want 1", len(got))
	}
	if got := mb.FolderMessages("INBOX"); len(got) != 0 {
		t.Fatalf("INBOX still holds %d messages after archive", len(got))
	}
}

// With no \Archive folder there is no safe guess. A guessed name could create
// or fill a folder the operator does not watch, so archive must fail loud.
func TestArchiveWithoutAnArchiveFolderFailsLoud(t *testing.T) {
	mb := NewMailbox()
	uid := mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	_, err := svc.ArchiveMail(context.Background(), "INBOX", uid)
	if err == nil || !strings.Contains(err.Error(), `\Archive`) {
		t.Fatalf("ArchiveMail with no archive folder: err = %v, want an error that names \\Archive", err)
	}
	if got := mb.FolderMessages("INBOX"); len(got) != 1 {
		t.Fatalf("INBOX holds %d messages, want the message left in place", len(got))
	}
}

func TestMoveOfAMissingUIDFails(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	if err := mb.AddFolder("Projects", ""); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})

	err := svc.MoveMail(context.Background(), "INBOX", 99, "Projects")
	if err == nil || !strings.Contains(err.Error(), "99") {
		t.Fatalf("MoveMail of uid 99: err = %v, want a not-found error that names the uid", err)
	}
}

func TestListFoldersReportsSpecialUse(t *testing.T) {
	mb := NewMailbox()
	if err := mb.AddFolder("Archive", `\Archive`); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	if err := mb.AddFolder(`Q3 "Plans"`, ""); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, nil)

	folders, err := svc.ListFolders(context.Background())
	if err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	got := map[string]string{}
	for _, f := range folders {
		got[f.Name] = f.SpecialUse
	}
	if _, ok := got["INBOX"]; !ok {
		t.Errorf("folders %v lack INBOX", got)
	}
	if got["Archive"] != `\Archive` {
		t.Errorf("Archive special use = %q, want \\Archive", got["Archive"])
	}
	if _, ok := got[`Q3 "Plans"`]; !ok {
		t.Errorf("folders %v lack the quoted name: the LIST parser lost the escape", got)
	}
}

// The poll records a UID in the metadata. read_mail takes that UID, so it must
// be the real IMAP UID and not a sequence number.
func TestPollRecordsTheRealUID(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Old", "old")
	uid := mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	if err := mb.AddFolder("Projects", ""); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})
	ctx := context.Background()
	if err := svc.MoveMail(ctx, "INBOX", 1, "Projects"); err != nil {
		t.Fatalf("MoveMail: %v", err)
	}

	if _, err := svc.PollOnceWithOptions(ctx, mail.PollOptions{IMAPSearch: mail.IMAPSearchAll}); err != nil {
		t.Fatalf("poll: %v", err)
	}
	msg, err := svc.Recv(ctx)
	if err != nil || msg == nil {
		t.Fatalf("Recv: %v, %v: the poll delivered nothing", msg, err)
	}
	if got := msg.Metadata["uid"]; got != uid {
		t.Fatalf("metadata uid = %v, want the IMAP UID %d (the sequence number is 1)", got, uid)
	}
}
