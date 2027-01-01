package appstate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func openThemeTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestInstallThemes_RejectsCatalogIDCollision: an app-bundled theme whose id
// collides with a builtin/catalog theme id must fail loudly at install. Theme ids
// share one namespace and FindThemeByID resolves builtin/catalog first, so a
// colliding app theme would be silently shadowed by the catalog theme — the app's
// authored colors discarded. Failing here forces the app to pick a unique id
// instead of shipping a theme that can never render.
func TestInstallThemes_RejectsCatalogIDCollision(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dracula.json"),
		[]byte(`{"id":"dracula","name":"App Dracula","variables":{"--bg":"#000000"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := installThemes(context.Background(), openThemeTestStore(t), dir)
	if err == nil {
		t.Fatal("expected collision with catalog id 'dracula' to fail loudly")
	}
	if !strings.Contains(err.Error(), "dracula") {
		t.Fatalf("error should name the colliding id: %v", err)
	}
}

// TestInstallThemes_InstallsNonCollidingTheme: a normal app theme (unique id)
// installs and is counted.
func TestInstallThemes_InstallsNonCollidingTheme(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starship.json"),
		[]byte(`{"id":"starship","name":"Starship Bridge","variables":{"--bg":"#050a12"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := installThemes(context.Background(), openThemeTestStore(t), dir)
	if err != nil || n != 1 {
		t.Fatalf("install non-colliding theme: n=%d err=%v", n, err)
	}
}
