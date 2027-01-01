package botcmd

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// /tools must name the tools the agent has, not point at /help.
func TestBotCommand_ToolsListsTheInventory(t *testing.T) {
	h := NewBotCommandHandler(nil, nil)
	h.SetToolNames(func() []string { return []string{"web_search", "read_mail"} })
	res, _ := h.TryHandle(context.Background(), "/tools", session.New("s1", "a", "B"))
	if !strings.Contains(res.Content, "Tools (2)") || !strings.Contains(res.Content, "read_mail\nweb_search") {
		t.Fatalf("got %q", res.Content)
	}
}

// /skills must name the installed skills, enabled and disabled apart.
func TestBotCommand_SkillsListsTheStore(t *testing.T) {
	store := testutil.TempStore(t)
	for _, row := range []struct {
		name    string
		enabled int
	}{{"triage", 1}, {"old", 0}} {
		if _, err := store.ExecContext(context.Background(),
			`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled) VALUES (?, ?, 'instruction', 'p', 'h', ?)`,
			row.name, row.name, row.enabled); err != nil {
			t.Fatal(err)
		}
	}
	h := NewBotCommandHandler(nil, store)
	res, _ := h.TryHandle(context.Background(), "/skills", session.New("s1", "a", "B"))
	if !strings.Contains(res.Content, "Skills enabled (1):\ntriage") || !strings.Contains(res.Content, "Disabled (1):\nold") {
		t.Fatalf("got %q", res.Content)
	}
}
