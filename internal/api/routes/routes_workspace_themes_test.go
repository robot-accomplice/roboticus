// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/themestate"
	"roboticus/internal/testutil"
)

func TestGetWorkspaceState(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, status, created_at)
		 VALUES ('worker-1', 'worker_one', 'auto', 'subagent', 1, 'registered', datetime('now'))`)
	handler := GetWorkspaceState(store, testConfig())
	req := httptest.NewRequest("GET", "/api/workspace/state", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	if body["status"] != "running" {
		t.Errorf("status = %v", body["status"])
	}
	if body["goroutines"].(float64) < 1 {
		t.Error("goroutines should be >= 1")
	}
	if body["idle_agents_count"].(float64) != 1 {
		t.Fatalf("idle_agents_count = %v, want only the non-orchestrator worker", body["idle_agents_count"])
	}
	agents := body["agents"].([]any)
	orchestrator := agents[0].(map[string]any)
	if orchestrator["role"] != "orchestrator" {
		t.Fatalf("first workspace agent role = %v, want orchestrator", orchestrator["role"])
	}
	if orchestrator["state"] != "sleeping" && orchestrator["state"] != "running" {
		t.Fatalf("orchestrator state = %v, want sleeping or running", orchestrator["state"])
	}
}

func TestGetWorkspaceState_OldSubagentSchemaStillListsWorkers(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `DROP TABLE sub_agents`)
	_, err := store.ExecContext(bgCtx, `CREATE TABLE sub_agents (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		display_name TEXT,
		model TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT 'specialist',
		description TEXT,
		skills_json TEXT,
		enabled INTEGER NOT NULL DEFAULT 1,
		session_count INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT (datetime('now')),
		fallback_models_json TEXT NOT NULL DEFAULT '[]',
		last_used_at TEXT
	)`)
	if err != nil {
		t.Fatalf("create old sub_agents schema: %v", err)
	}
	_, err = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at)
		 VALUES ('worker-old', 'old_worker', 'auto', 'subagent', 1, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed old subagent: %v", err)
	}

	handler := GetWorkspaceState(store, testConfig())
	req := httptest.NewRequest("GET", "/api/workspace/state", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["idle_agents_count"].(float64) != 1 {
		t.Fatalf("idle_agents_count = %v, want 1", body["idle_agents_count"])
	}
	agents := body["agents"].([]any)
	if len(agents) != 2 {
		t.Fatalf("agents = %d, want orchestrator + old schema worker", len(agents))
	}
}

func TestGetSemanticCategories(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence) VALUES ('s1', 'facts', 'k1', 'v1', 0.9)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence) VALUES ('s2', 'facts', 'k2', 'v2', 0.8)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence) VALUES ('s3', 'prefs', 'k3', 'v3', 0.7)`)

	handler := GetSemanticCategories(store)
	req := httptest.NewRequest("GET", "/api/memory/semantic/categories", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	cats := body["categories"].([]any)
	if len(cats) != 2 {
		t.Errorf("got %d categories, want 2", len(cats))
	}
}

func TestGetThemeCatalog(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetThemeCatalog(store)
	req := httptest.NewRequest("GET", "/api/themes/catalog", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	themes := body["themes"].([]any)
	if want := len(themestate.BuiltinThemes()) + len(themestate.CatalogThemes()); len(themes) != want {
		t.Errorf("got %d themes, want %d (every builtin and catalog theme)", len(themes), want)
	}
}

func TestGetThemeCatalog_ResolvesBundledTexturePreview(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetThemeCatalog(store)
	req := httptest.NewRequest("GET", "/api/themes/catalog", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	themes := body["themes"].([]any)
	for _, raw := range themes {
		theme := raw.(map[string]any)
		if theme["id"] != "psychedelic-freakout-marble" {
			continue
		}
		textures := theme["textures"].(map[string]any)
		bodyTexture := textures["body"].(map[string]any)
		if got := bodyTexture["value"]; got != "url(/api/themes/psychedelic-freakout-marble/textures/body.jpg)" {
			t.Fatalf("bundled preview texture = %v", got)
		}
		return
	}
	t.Fatal("psychedelic-freakout-marble not found in theme catalog")
}

func TestInstallCatalogThemeAndActivate(t *testing.T) {
	store := testutil.TempStore(t)

	installReq := httptest.NewRequest("POST", "/api/themes/catalog/install", strings.NewReader(`{"id":"dracula"}`))
	installRec := httptest.NewRecorder()
	InstallCatalogTheme(store, nil).ServeHTTP(installRec, installReq)
	if installRec.Code != http.StatusOK {
		t.Fatalf("install status = %d", installRec.Code)
	}

	setReq := httptest.NewRequest("PUT", "/api/themes/active", strings.NewReader(`{"theme_id":"dracula"}`))
	setRec := httptest.NewRecorder()
	SetActiveTheme(store).ServeHTTP(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("set status = %d", setRec.Code)
	}

	getReq := httptest.NewRequest("GET", "/api/themes/active", nil)
	getRec := httptest.NewRecorder()
	GetActiveTheme(store).ServeHTTP(getRec, getReq)
	body := jsonBody(t, getRec)
	if body["id"] != "dracula" {
		t.Errorf("active theme = %v, want dracula", body["id"])
	}
}

func TestInstallCatalogTheme_MaterializesBundledTexture(t *testing.T) {
	store := testutil.TempStore(t)
	home := t.TempDir()
	testutil.SetHome(t, home)

	installReq := httptest.NewRequest("POST", "/api/themes/catalog/install", strings.NewReader(`{"id":"psychedelic-freakout-marble"}`))
	installRec := httptest.NewRecorder()
	InstallCatalogTheme(store, nil).ServeHTTP(installRec, installReq)
	if installRec.Code != http.StatusOK {
		t.Fatalf("install status = %d", installRec.Code)
	}

	manifestPath := filepath.Join(home, ".roboticus", "themes", "psychedelic-freakout-marble", "manifest.json")
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("manifest not written: %v", err)
	}
	texturePath := filepath.Join(home, ".roboticus", "themes", "psychedelic-freakout-marble", "textures", "body.jpg")
	info, err := os.Stat(texturePath)
	if err != nil {
		t.Fatalf("bundled texture not materialized: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("bundled texture was written but empty")
	}
}

func TestGetSetActiveTheme(t *testing.T) {
	store := testutil.TempStore(t)

	// Set theme.
	setReq := httptest.NewRequest("PUT", "/api/themes/active",
		strings.NewReader(`{"theme_id":"crt-green"}`))
	setRec := httptest.NewRecorder()
	SetActiveTheme(store).ServeHTTP(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("set status = %d", setRec.Code)
	}

	// Get theme.
	getReq := httptest.NewRequest("GET", "/api/themes/active", nil)
	getRec := httptest.NewRecorder()
	GetActiveTheme(store).ServeHTTP(getRec, getReq)
	body := jsonBody(t, getRec)
	if body["id"] != "crt-green" {
		t.Errorf("active theme = %v, want crt-green", body["id"])
	}
}
