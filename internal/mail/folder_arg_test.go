package mail

import "testing"

// list_mail_folders prints a folder as `Name (\Mark)`. The model passed that whole line back as the
// folder, and the server refused it. Recorded bytes, turn 6058e2da, 2026-12-05:
//
//	imap open folder Drafts (\Drafts): imap: A003 NO no such mailbox
//
// The listing's output is the contract: every folder name it prints must open.
func TestFolderNameAcceptsTheListingForm(t *testing.T) {
	cases := map[string]string{
		`Drafts (\Drafts)`:    "Drafts",
		`Sent (\Sent)`:        "Sent",
		`All Mail (\All)`:     "All Mail",
		`Spam (\Junk)`:        "Spam",
		"Drafts":              "Drafts",
		"Labels/Review Later": "Labels/Review Later",
		// A mark that is not a special use is part of a real name and stays.
		`Notes (\Personal)`: `Notes (\Personal)`,
		"":                  "",
	}
	for arg, want := range cases {
		if got := FolderName(arg); got != want {
			t.Errorf("FolderName(%q) = %q, want %q", arg, got, want)
		}
	}
}

func TestResolveFolderBySpecialUse(t *testing.T) {
	folders := []MailFolder{
		{Name: "INBOX"},
		{Name: "Sent", SpecialUse: `\Sent`},
		{Name: "Drafts", SpecialUse: `\Drafts`},
		{Name: "Trash", SpecialUse: `\Trash`},
		{Name: "Archive", SpecialUse: `\Archive`},
		{Name: "Spam", SpecialUse: `\Junk`},
	}

	cases := map[string]string{
		"Sent Mail":      "Sent",
		"Sent Items":     "Sent",
		"[Gmail]/Sent":   "Sent",
		"INBOX.Sent":     "Sent",
		"INBOX/Drafts":   "Drafts",
		"Junk":           "Spam",
		"[Gmail]/Spam":   "Spam",
		"Deleted Items":  "Trash",
		"[Gmail]/Trash":  "Trash",
		"Draft":          "Drafts",
	}
	for alias, want := range cases {
		got, ok := resolveFolderBySpecialUse(folders, alias)
		if !ok || got != want {
			t.Errorf("resolveFolderBySpecialUse(%q) = (%q, %v), want (%q, true)", alias, got, ok, want)
		}
	}

	// Gmail-style folder list without \Archive falls back to \All for "Archive".
	gmailFolders := []MailFolder{
		{Name: "INBOX"},
		{Name: "[Gmail]/Sent Mail", SpecialUse: `\Sent`},
		{Name: "[Gmail]/All Mail", SpecialUse: `\All`},
	}
	if got, ok := resolveFolderBySpecialUse(gmailFolders, "[Gmail]/Sent"); !ok || got != "[Gmail]/Sent Mail" {
		t.Errorf("resolveFolderBySpecialUse(gmail, [Gmail]/Sent) = (%q, %v), want ([Gmail]/Sent Mail, true)", got, ok)
	}
	if got, ok := resolveFolderBySpecialUse(gmailFolders, "Archive"); !ok || got != "[Gmail]/All Mail" {
		t.Errorf("resolveFolderBySpecialUse(gmail, Archive) = (%q, %v), want ([Gmail]/All Mail, true)", got, ok)
	}

	if got, ok := resolveFolderBySpecialUse(folders, "Custom/Project"); ok {
		t.Errorf("non-alias folder should not resolve, got (%q, true)", got)
	}
}
