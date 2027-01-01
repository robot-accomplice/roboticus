package mailsim

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

// A draft is for the operator to review and send. It must land in the folder
// the server marks \Drafts, flagged \Draft, with the recipient, subject and
// body the agent wrote, and it must not go out over SMTP.
func TestSaveDraftLandsInTheDraftsFolderAndIsNotSent(t *testing.T) {
	mb := NewMailbox()
	if err := mb.AddFolder("Drafts", `\Drafts`); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, nil)

	draft, err := svc.SaveDraft(context.Background(), "zack@example.com", "Board pack", "Line one.\nLine two.")
	if err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}

	msgs := mb.FolderMessages("Drafts")
	if len(msgs) != 1 {
		t.Fatalf("Drafts holds %d messages, want 1", len(msgs))
	}
	got := msgs[0]
	if !got.Draft || got.To != "zack@example.com" || got.Subject != "Board pack" {
		t.Fatalf("draft = %+v, want a \\Draft to zack@example.com with subject Board pack", got)
	}
	if !strings.Contains(got.Body, "Line one.") || !strings.Contains(got.Body, "Line two.") {
		t.Fatalf("draft body %q lost a line", got.Body)
	}
	if draft.Folder != "Drafts" || draft.UID != got.ID {
		t.Fatalf("SaveDraft returned %+v, want folder Drafts and UID %d", draft, got.ID)
	}
	if sent := mb.Sent(); len(sent) != 0 {
		t.Fatalf("a draft was sent: %+v", sent)
	}
}

// With no \Drafts folder the save must fail and name the cause. A guessed name
// could put the draft where the operator never looks.
func TestSaveDraftFailsWithoutADraftsFolder(t *testing.T) {
	mb := NewMailbox()
	if err := mb.AddFolder("Drafts", ""); err != nil { // the name alone is not enough
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, nil)

	_, err := svc.SaveDraft(context.Background(), "zack@example.com", "s", "b")
	if err == nil || !strings.Contains(err.Error(), `\Drafts`) {
		t.Fatalf("err = %v, want a refusal that names \\Drafts", err)
	}
	if n := len(mb.FolderMessages("Drafts")); n != 0 {
		t.Fatalf("Drafts holds %d messages, want none", n)
	}
}

// A line break in a header value would let the agent add headers to the
// draft. The guard is the one Send uses, so it must refuse before APPEND.
func TestSaveDraftRefusesALineBreakInAHeader(t *testing.T) {
	mb := NewMailbox()
	if err := mb.AddFolder("Drafts", `\Drafts`); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, nil)

	_, err := svc.SaveDraft(context.Background(), "zack@example.com", "Hi\r\nBcc: eve@example.com", "b")
	if !errors.Is(err, mail.ErrUnsafeHeader) {
		t.Fatalf("err = %v, want ErrUnsafeHeader", err)
	}
	if n := len(mb.FolderMessages("Drafts")); n != 0 {
		t.Fatalf("Drafts holds %d messages, want none", n)
	}
}

// A draft reply must thread like a sent reply, so the operator who sends it
// from the mail client continues the conversation.
func TestSaveDraftThreadsToTheLatestInboundMessage(t *testing.T) {
	mb := NewMailbox()
	mb.Inject("zack@example.com", "Budget", "Please confirm the budget.")
	if err := mb.AddFolder("Drafts", `\Drafts`); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	_, svc := startIMAP(t, mb, []string{"zack@example.com"})
	ctx := context.Background()
	if _, err := svc.PollOnceWithOptions(ctx, mail.PollOptions{IMAPSearch: mail.IMAPSearchAll}); err != nil {
		t.Fatalf("poll: %v", err)
	}

	if _, err := svc.SaveDraft(ctx, "zack@example.com", "Re: Budget", "Confirmed."); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	msgs := mb.FolderMessages("Drafts")
	if len(msgs) != 1 {
		t.Fatalf("Drafts holds %d messages, want 1", len(msgs))
	}
	if got := headerValue(msgs[0].Raw, "In-Reply-To"); got != "<sim-1@mailsim.local>" {
		t.Fatalf("draft In-Reply-To = %q, want the inbound message", got)
	}
}
