package botcmd

import (
	"context"
	"fmt"
	"strings"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/session"
)

// SetTurnBackupRoot overrides the base directory used by /backups and /undo.
// When empty, DefaultTurnBackupRoot() (under the kopos data directory) is used.
func (h *BotCommandHandler) SetTurnBackupRoot(root string) {
	h.turnBackupRoot = root
}

func (h *BotCommandHandler) cmdBackups(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	return h.listSessionBackupsReply(s), nil
}

func (h *BotCommandHandler) cmdUndo(_ context.Context, args string, s *session.Session) (*Reply, error) {
	arg := strings.TrimSpace(args)
	if strings.EqualFold(arg, "list") {
		return h.listSessionBackupsReply(s), nil
	}
	sid := ""
	if s != nil {
		sid = s.ID
	}
	manifest, err := agenttools.RestoreTurnBackup(h.turnBackupRoot, sid, arg, nil)
	if err != nil {
		return &Reply{
			SessionID: sid,
			Content:   fmt.Sprintf("Could not restore files: %v", err),
		}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Restored %d file(s) from request `%s`:\n", len(manifest.Entries), manifest.RequestID)
	for _, e := range manifest.Entries {
		if e.Existed {
			fmt.Fprintf(&b, "- restored `%s` to pre-request content\n", e.OriginalPath)
		} else {
			fmt.Fprintf(&b, "- removed newly created `%s`\n", e.OriginalPath)
		}
	}
	return &Reply{
		SessionID: sid,
		Content:   strings.TrimRight(b.String(), "\n"),
	}, nil
}

func (h *BotCommandHandler) listSessionBackupsReply(s *session.Session) *Reply {
	sid := ""
	if s != nil {
		sid = s.ID
	}
	manifests, err := agenttools.ListSessionTurnBackups(h.turnBackupRoot, sid)
	if err != nil {
		return &Reply{
			SessionID: sid,
			Content:   fmt.Sprintf("Could not list file backups: %v", err),
		}
	}
	if len(manifests) == 0 {
		return &Reply{
			SessionID: sid,
			Content:   "No reversible file backups recorded for this session.",
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "File backups for this session (%d request(s)):\n", len(manifests))
	for _, m := range manifests {
		paths := make([]string, 0, len(m.Entries))
		for _, e := range m.Entries {
			paths = append(paths, e.OriginalPath)
		}
		fmt.Fprintf(&b, "- `%s` (%s): %s\n", m.RequestID, m.CreatedAt, strings.Join(paths, ", "))
	}
	b.WriteString("Use `/undo` to restore the latest request, or `/undo <request_id>` for a specific request.")
	return &Reply{
		SessionID: sid,
		Content:   b.String(),
	}
}
