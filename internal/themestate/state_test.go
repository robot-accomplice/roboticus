package themestate

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

// starshipThemeJSON is tabletop-gm's app-bundled "Starship Bridge" theme. Its id
// does not collide with any builtin/catalog theme, so it exercises the core new
// capability: resolving an arbitrary DB-installed theme from its stored content.
const starshipThemeJSON = `{
  "id": "starship",
  "name": "Starship Bridge",
  "description": "Cool blues and holographic cyan",
  "author": "Roboticus Apps",
  "swatch": "#00b4d8",
  "variables": {"--bg": "#050a12", "--accent": "#00b4d8"}
}`

func openTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestFindThemeByID_ResolvesAppInstalledTheme is the core contract of app-bundled
// theme support: a theme that exists only as DB-stored content (not in the
// hardcoded builtin/catalog lists) must still resolve. Before this support
// existed FindThemeByID could only return builtin + hardcoded catalog entries, so
// an app theme like "starship" was unresolvable and could never be activated.
func TestFindThemeByID_ResolvesAppInstalledTheme(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if err := db.NewRouteQueries(store).InstallTheme(ctx, "starship", "Starship Bridge", starshipThemeJSON); err != nil {
		t.Fatalf("install app theme: %v", err)
	}

	got, ok := FindThemeByID(ctx, store, "starship")
	if !ok {
		t.Fatal("app-installed theme did not resolve")
	}
	// Resolve the stored content, not a placeholder: the variables drive rendering,
	// so a hit that dropped them would be a silent answer-fidelity failure.
	if got.Name != "Starship Bridge" || got.Variables["--accent"] != "#00b4d8" {
		t.Fatalf("resolved theme lost content: %+v", got)
	}
}

// TestSetActiveTheme_AppInstalledTheme encodes WHY the resolution change matters:
// the whole point is that an app's default theme can be activated. SetActiveTheme
// validates through FindThemeByID, so an unresolvable theme would be rejected.
func TestSetActiveTheme_AppInstalledTheme(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if err := db.NewRouteQueries(store).InstallTheme(ctx, "starship", "Starship Bridge", starshipThemeJSON); err != nil {
		t.Fatalf("install app theme: %v", err)
	}
	if err := SetActiveTheme(ctx, store, "starship"); err != nil {
		t.Fatalf("activate app theme: %v", err)
	}
	if active := ActiveTheme(ctx, store); active.ID != "starship" {
		t.Fatalf("active theme = %q, want starship", active.ID)
	}
}

// TestFindThemeByID_BuiltinNotRegressed guards the task's explicit constraint:
// builtin themes must still resolve, with no store interaction required.
func TestFindThemeByID_BuiltinNotRegressed(t *testing.T) {
	if t0, ok := FindThemeByID(context.Background(), nil, "ai-purple"); !ok || t0.Source != "builtin" {
		t.Fatalf("builtin ai-purple regressed: ok=%v source=%q", ok, t0.Source)
	}
}

// TestFindThemeByID_InstalledCatalogNotRegressed guards the other half of the
// constraint: an installed catalog theme still resolves to its catalog manifest.
func TestFindThemeByID_InstalledCatalogNotRegressed(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := InstallCatalogTheme(ctx, store, nil, "dracula"); err != nil {
		t.Fatalf("install catalog theme: %v", err)
	}
	got, ok := FindThemeByID(ctx, store, "dracula")
	if !ok || got.Name != "Dracula" {
		t.Fatalf("catalog dracula regressed: ok=%v name=%q", ok, got.Name)
	}
}

// TestFindThemeByID_UnknownReturnsFalse guards the resolution gate: an id that is
// neither builtin nor installed must report not-found, not a zero-value hit.
func TestFindThemeByID_UnknownReturnsFalse(t *testing.T) {
	if _, ok := FindThemeByID(context.Background(), openTestStore(t), "no-such-theme"); ok {
		t.Fatal("unknown theme id should not resolve")
	}
}

// TestIsReservedThemeID covers the collision gate that app-theme install relies on:
// builtin and catalog ids are reserved (resolved ahead of installed content), an
// unused id is not.
func TestIsReservedThemeID(t *testing.T) {
	for _, id := range []string{"ai-purple", "dracula", "parchment"} {
		if !IsReservedThemeID(id) {
			t.Errorf("%q should be reserved (builtin/catalog)", id)
		}
	}
	if IsReservedThemeID("starship") {
		t.Error("non-catalog id 'starship' should not be reserved")
	}
}
