package botcmd

import (
	"context"
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/session"
)

// SetTurnBackupRoot overrides the base directory used by /backups and /undo.
// When empty, DefaultTurnBackupRoot() (under the roboticus data directory) is used.
func (h *BotCommandHandler) SetTurnBackupRoot(root string) {
	h.turnBackupRoot = root
}

func (h *BotCommandHandler) cmdBackups(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	return h.listSessionBackupsReply(s), nil
}

func (h *BotCommandHandler) cmdUndo(_ context.Context, args string, s *session.Session) (*Reply, error) {
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 1 && strings.EqualFold(fields[0], "list") {
		return h.listSessionBackupsReply(s), nil
	}
	var (
		reqID string
		force bool
	)
	for _, f := range fields {
		switch strings.ToLower(f) {
		case "--force", "-f", "force":
			force = true
		default:
			if reqID == "" {
				reqID = f
			}
		}
	}
	sid := ""
	if s != nil {
		sid = s.ID
	}
	manifest, err := agenttools.RestoreTurnBackupWithOptions(h.turnBackupRoot, sid, reqID, nil, agenttools.RestoreTurnBackupOptions{Force: force})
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
	if manifest.PreUndoBackupDir != "" {
		fmt.Fprintf(&b, "Pre-undo safety copy saved in `%s`.", manifest.PreUndoBackupDir)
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
		status := ""
		if m.UndoneAt != "" {
			status = " [undone]"
		}
		fmt.Fprintf(&b, "- `%s` (%s)%s: %s\n", m.RequestID, m.CreatedAt, status, strings.Join(paths, ", "))
	}
	b.WriteString("Use `/undo` to restore the latest request, `/undo <request_id>` for a specific request, or add `--force` to overwrite later edits.")
	return &Reply{
		SessionID: sid,
		Content:   b.String(),
	}
}
