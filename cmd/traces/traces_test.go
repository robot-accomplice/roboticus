package traces

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"roboticus/internal/db"
)

// withTracesStore seeds a temp turn_diagnostics store and points viper at it so
// the command's normal config-resolution path (cmdutil.LoadConfig →
// database.path) opens it — never production state.db.
func withTracesStore(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "traces.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open traces db: %v", err)
	}
	seed(t, store)
	if err := store.Close(); err != nil {
		t.Fatalf("close traces db: %v", err)
	}
	oldDB := viper.GetString("database.path")
	viper.Set("database.path", dbPath)
	t.Cleanup(func() { viper.Set("database.path", oldDB) })
}

func seedPrompt(t *testing.T, store *db.Store, id, turnID, sessionID, createdAt, promptJSON string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostics (id, turn_id, session_id, request_messages_json, created_at)
		 VALUES (?, ?, ?, ?, ?)`, id, turnID, sessionID, promptJSON, createdAt)
	if err != nil {
		t.Fatalf("seed turn_diagnostics: %v", err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = write
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = buf.ReadFrom(read)
		close(done)
	}()
	fn()
	_ = write.Close()
	os.Stdout = original
	<-done
	return buf.String()
}

// TestTracesCommandRegistered verifies the group + subcommand exist and --help
// works.
func TestTracesCommandRegistered(t *testing.T) {
	cmds := Commands()
	if len(cmds) != 1 {
		t.Fatalf("Commands() returned %d commands, want 1", len(cmds))
	}
	root := cmds[0]
	if root.Name() != "traces" {
		t.Fatalf("group command name = %q, want traces", root.Name())
	}
	var prompt bool
	for _, sub := range root.Commands() {
		if sub.Name() == "prompt" {
			prompt = true
		}
	}
	if !prompt {
		t.Fatalf("traces group missing 'prompt' subcommand")
	}

	// --help must execute cleanly.
	root.SetArgs([]string{"prompt", "--help"})
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	if err := root.Execute(); err != nil {
		t.Fatalf("traces prompt --help: %v", err)
	}
	if !strings.Contains(out.String(), "prompt") {
		t.Fatalf("help output missing usage:\n%s", out.String())
	}
}

// TestTracesPrompt_RendersRolesContentAndMarkers seeds a turn whose capture has
// a truncated message and a clipped turn, then asserts the rendered output is
// legible: roles, content, and the truncation/clip markers are all present.
func TestTracesPrompt_RendersRolesContentAndMarkers(t *testing.T) {
	withTracesStore(t, func(t *testing.T, store *db.Store) {
		seedPrompt(t, store, "td-1", "turn-bleed", "sess-1", "2026-06-18T00:00:00Z",
			`{"messages":[`+
				`{"role":"system","content":"SYSTEM_GROUNDING_LINE","total_bytes":21},`+
				`{"role":"user","content":"RAW_HISTORY_BLEED","truncated":true,"total_bytes":9000}`+
				`],"total_messages":5,"clipped":true}`)
	})

	out := captureStdout(t, func() {
		if err := runPrompt(context.Background(), "turn-bleed", "", 0); err != nil {
			t.Fatalf("runPrompt: %v", err)
		}
	})

	for _, want := range []string{
		"turn-bleed",            // turn id echoed
		"system",                // role label (raw role, lowercased by CLIRoleLabel)
		"SYSTEM_GROUNDING_LINE", // content of recall/system message
		"user",                  // role label
		"RAW_HISTORY_BLEED",     // content of raw-history message
		"truncated",             // per-message truncation marker
		"clipped",               // turn-level clip marker
		"5",                     // total_messages (so reader knows messages were dropped)
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("prompt output missing %q:\n%s", want, out)
		}
	}
}

// TestTracesPrompt_EmptyCaptureIsHonest asserts that a turn with NULL/empty
// request_messages_json reports the absence clearly instead of failing silently
// or printing nothing.
func TestTracesPrompt_EmptyCaptureIsHonest(t *testing.T) {
	withTracesStore(t, func(t *testing.T, store *db.Store) {
		seedPrompt(t, store, "td-empty", "turn-empty", "sess-1", "2026-06-18T00:00:00Z", "")
	})

	out := captureStdout(t, func() {
		if err := runPrompt(context.Background(), "turn-empty", "", 0); err != nil {
			t.Fatalf("runPrompt: %v", err)
		}
	})
	if !strings.Contains(strings.ToLower(out), "no assembled prompt") {
		t.Fatalf("empty capture not surfaced honestly:\n%s", out)
	}
}

// TestTracesPrompt_BySession walks the most-recent turns of a session.
func TestTracesPrompt_BySession(t *testing.T) {
	withTracesStore(t, func(t *testing.T, store *db.Store) {
		seedPrompt(t, store, "td-a", "turn-a", "sess-Z", "2026-06-18T00:00:01Z", `{"messages":[{"role":"user","content":"FIRST_TURN"}],"total_messages":1}`)
		seedPrompt(t, store, "td-b", "turn-b", "sess-Z", "2026-06-18T00:00:02Z", `{"messages":[{"role":"user","content":"SECOND_TURN"}],"total_messages":1}`)
	})

	out := captureStdout(t, func() {
		if err := runPrompt(context.Background(), "", "sess-Z", 5); err != nil {
			t.Fatalf("runPrompt by session: %v", err)
		}
	})
	for _, want := range []string{"turn-a", "turn-b", "FIRST_TURN", "SECOND_TURN"} {
		if !strings.Contains(out, want) {
			t.Fatalf("session output missing %q:\n%s", want, out)
		}
	}
}
