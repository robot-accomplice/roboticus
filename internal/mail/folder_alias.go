package mail

import (
	"context"
	"fmt"
	"strings"
)

// specialUseAliases maps common human and client folder names (lowercased)
// to their RFC 6154 SPECIAL-USE attribute.
var specialUseAliases = map[string]string{
	"sent":             `\Sent`,
	"sent mail":        `\Sent`,
	"sent items":       `\Sent`,
	"sent messages":    `\Sent`,
	"drafts":           `\Drafts`,
	"draft":            `\Drafts`,
	"trash":            `\Trash`,
	"deleted":          `\Trash`,
	"deleted items":    `\Trash`,
	"deleted messages": `\Trash`,
	"bin":              `\Trash`,
	"archive":          `\Archive`,
	"archived":         `\Archive`,
	"all mail":         `\All`,
	"all":              `\All`,
	"spam":             `\Junk`,
	"junk":             `\Junk`,
	"junk e-mail":      `\Junk`,
	"junk email":       `\Junk`,
	"bulk mail":        `\Junk`,
	"flagged":          `\Flagged`,
	"starred":          `\Flagged`,
}

// specialUseForAlias returns the RFC 6154 special-use attribute for a common
// folder alias, or ("", false) when folder is not a known alias. Common provider
// prefixes such as "[Gmail]/", "[Google Mail]/", "INBOX.", and "INBOX/" are
// stripped so guesses like "[Gmail]/Sent" resolve to \Sent.
func specialUseForAlias(folder string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(folder))
	for _, prefix := range []string{"[gmail]/", "[google mail]/", "inbox.", "inbox/"} {
		if strings.HasPrefix(key, prefix) {
			key = strings.TrimSpace(strings.TrimPrefix(key, prefix))
			break
		}
	}
	attr, ok := specialUseAliases[key]
	return attr, ok
}

// resolveFolderBySpecialUse finds the canonical folder name in folders whose
// RFC 6154 SpecialUse matches folder's alias. On providers like Gmail that do
// not expose \Archive, an "Archive" alias falls back to \All ([Gmail]/All Mail).
func resolveFolderBySpecialUse(folders []MailFolder, folder string) (string, bool) {
	attr, ok := specialUseForAlias(folder)
	if !ok {
		return "", false
	}
	for _, f := range folders {
		if f.Name != "" && strings.EqualFold(f.SpecialUse, attr) {
			return f.Name, true
		}
	}
	if strings.EqualFold(attr, `\Archive`) {
		for _, f := range folders {
			if f.Name != "" && strings.EqualFold(f.SpecialUse, `\All`) {
				return f.Name, true
			}
		}
	}
	return "", false
}

// resolveSpecialUseAlias queries LIST once when an exact folder open fails on a
// known alias (for example, "Sent Mail" on a server whose \Sent folder is "Sent").
func (s *Service) resolveSpecialUseAlias(ctx context.Context, folder string) (string, bool) {
	if _, ok := specialUseForAlias(folder); !ok {
		return "", false
	}
	folders, err := s.ListFolders(ctx)
	if err != nil {
		return "", false
	}
	return resolveFolderBySpecialUse(folders, folder)
}

// openFolder connects and opens a folder: EXAMINE when readOnly, else SELECT.
// When an exact open fails on a known special-use alias (such as "Sent Mail"
// for a server whose \Sent mailbox is "Sent"), it resolves the canonical name
// via LIST and retries once. It returns the folder name it opened.
func (s *Service) openFolder(ctx context.Context, folder string, readOnly bool) (*imapConn, string, error) {
	folder = FolderName(folder)
	if folder == "" {
		folder = inboxFolder
	}
	conn, err := s.openFolderExact(ctx, folder, readOnly)
	if err == nil {
		return conn, folder, nil
	}
	resolved, ok := s.resolveSpecialUseAlias(ctx, folder)
	if !ok || strings.EqualFold(resolved, folder) {
		return nil, "", err
	}
	conn, retryErr := s.openFolderExact(ctx, resolved, readOnly)
	if retryErr != nil {
		return nil, "", err
	}
	return conn, resolved, nil
}

func (s *Service) openFolderExact(ctx context.Context, folder string, readOnly bool) (*imapConn, error) {
	quoted, err := imapQuote(folder)
	if err != nil {
		return nil, fmt.Errorf("folder: %w", err)
	}
	conn, err := s.imapOpen(ctx)
	if err != nil {
		return nil, err
	}
	verb := "SELECT"
	if readOnly {
		verb = "EXAMINE"
	}
	if err := imapCommand(conn, verb+" "+quoted); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("imap open folder %s: %w", folder, err)
	}
	return conn, nil
}
