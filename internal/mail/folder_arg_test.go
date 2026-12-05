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
