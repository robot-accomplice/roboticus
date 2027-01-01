// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// ─── Skills ───

func seedSkill(t *testing.T, store *db.Store, id, name string, enabled int) {
	t.Helper()
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, version, risk_level, created_at)
		 VALUES (?, ?, 'instruction', '/tmp/test.md', 'abc123', ?, '1.0.0', 'Safe', datetime('now'))`,
		id, name, enabled)
	if err != nil {
		t.Fatalf("seedSkill: %v", err)
	}
}

func TestDeleteSkill_Success(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "test-skill", 1)

	r := chi.NewRouter()
	r.Delete("/skills/{id}", DeleteSkill(store))

	req := httptest.NewRequest("DELETE", "/skills/sk1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestDeleteSkill_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chi.NewRouter()
	r.Delete("/skills/{id}", DeleteSkill(store))

	req := httptest.NewRequest("DELETE", "/skills/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestToggleSkill_Success(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "test-skill", 1)

	r := chi.NewRouter()
	r.Post("/skills/{id}/toggle", ToggleSkill(store))

	req := httptest.NewRequest("POST", "/skills/sk1/toggle", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Verify it was toggled to disabled.
	var enabled int
	row := store.QueryRowContext(bgCtx, `SELECT enabled FROM skills WHERE id = 'sk1'`)
	_ = row.Scan(&enabled)
	if enabled != 0 {
		t.Errorf("enabled = %d, want 0 after toggle", enabled)
	}
}

func TestToggleSkill_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chi.NewRouter()
	r.Post("/skills/{id}/toggle", ToggleSkill(store))

	req := httptest.NewRequest("POST", "/skills/ghost/toggle", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetSkill_Success(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "my-skill", 1)

	r := chi.NewRouter()
	r.Get("/skills/{id}", GetSkill(store))

	req := httptest.NewRequest("GET", "/skills/sk1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["name"] != "my-skill" {
		t.Errorf("name = %v", body["name"])
	}
	if body["kind"] != "instruction" {
		t.Errorf("kind = %v", body["kind"])
	}
	if body["enabled"] != true {
		t.Errorf("enabled = %v", body["enabled"])
	}
}

func TestGetSkill_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chi.NewRouter()
	r.Get("/skills/{id}", GetSkill(store))

	req := httptest.NewRequest("GET", "/skills/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestUpdateSkill_Success(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "my-skill", 1)

	r := chi.NewRouter()
	r.Put("/skills/{id}", UpdateSkill(store))

	req := httptest.NewRequest("PUT", "/skills/sk1",
		strings.NewReader(`{"description":"new desc","risk_level":"Caution","version":"2.0.0"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "updated" {
		t.Errorf("status = %v", body["status"])
	}

	// Verify fields were updated.
	var desc, risk, version string
	row := store.QueryRowContext(bgCtx, `SELECT description, risk_level, version FROM skills WHERE id = 'sk1'`)
	_ = row.Scan(&desc, &risk, &version)
	if desc != "new desc" {
		t.Errorf("description = %v", desc)
	}
	if risk != "Caution" {
		t.Errorf("risk_level = %v", risk)
	}
	if version != "2.0.0" {
		t.Errorf("version = %v", version)
	}
}

func TestUpdateSkill_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)

	r := chi.NewRouter()
	r.Put("/skills/{id}", UpdateSkill(store))

	req := httptest.NewRequest("PUT", "/skills/sk1", strings.NewReader(`bad json`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestAuditSkills(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "skill-a", 1)
	seedSkill(t, store, "sk2", "skill-b", 1)
	seedSkill(t, store, "sk3", "skill-c", 0)

	handler := AuditSkills(store)
	req := httptest.NewRequest("GET", "/api/skills/audit", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["total_count"].(float64) != 3 {
		t.Errorf("total_count = %v, want 3", body["total_count"])
	}
	if body["active_count"].(float64) != 2 {
		t.Errorf("active_count = %v, want 2", body["active_count"])
	}
	if body["disabled_count"].(float64) != 1 {
		t.Errorf("disabled_count = %v, want 1", body["disabled_count"])
	}
}

func TestAuditSkills_Empty(t *testing.T) {
	store := testutil.TempStore(t)

	handler := AuditSkills(store)
	req := httptest.NewRequest("GET", "/api/skills/audit", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["total_count"].(float64) != 0 {
		t.Errorf("total_count = %v, want 0", body["total_count"])
	}
}

func TestActivateSkillFromCatalog_Success(t *testing.T) {
	store := testutil.TempStore(t)
	seedSkill(t, store, "sk1", "my-skill", 0)

	handler := ActivateSkillFromCatalog(store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/activate",
		strings.NewReader(`{"name":"my-skill"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "activated" {
		t.Errorf("status = %v", body["status"])
	}

	// Verify enabled.
	var enabled int
	row := store.QueryRowContext(bgCtx, `SELECT enabled FROM skills WHERE name = 'my-skill'`)
	_ = row.Scan(&enabled)
	if enabled != 1 {
		t.Errorf("enabled = %d, want 1 after activation", enabled)
	}
}

func TestActivateSkillFromCatalog_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	handler := ActivateSkillFromCatalog(store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/activate",
		strings.NewReader(`{"name":"nonexistent"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestActivateSkillFromCatalog_EmptyName(t *testing.T) {
	store := testutil.TempStore(t)

	handler := ActivateSkillFromCatalog(store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/activate",
		strings.NewReader(`{"name":""}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestInstallSkillFromCatalog_MissingFields(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := defaultTestConfig()

	handler := InstallSkillFromCatalog(cfg, store)

	// Missing name.
	req := httptest.NewRequest("POST", "/api/skills/catalog/install",
		strings.NewReader(`{"content":"# Test"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for missing name", rec.Code)
	}

	// Missing content.
	req = httptest.NewRequest("POST", "/api/skills/catalog/install",
		strings.NewReader(`{"name":"test"}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for missing content", rec.Code)
	}
}

func TestInstallSkillFromCatalog_Success(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := defaultTestConfig()
	cfg.Skills.Directory = t.TempDir()

	handler := InstallSkillFromCatalog(cfg, store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/install",
		strings.NewReader(`{"name":"greeting","content":"# Greeting Skill\nSay hello."}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["name"] != "greeting" {
		t.Errorf("name = %v", body["name"])
	}
	if body["status"] != "installed" {
		t.Errorf("status = %v", body["status"])
	}
	path, _ := body["path"].(string)
	if path == "" {
		t.Fatal("expected install path")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read installed skill: %v", err)
	}
	if !strings.Contains(string(data), "name: greeting") {
		t.Fatalf("unexpected installed artifact:\n%s", string(data))
	}
	row, err := db.NewSkillsRepository(store).GetByName(context.Background(), "greeting")
	if err != nil {
		t.Fatalf("GetByName: %v", err)
	}
	if row == nil || row.SourcePath != path || row.Kind != "instruction" {
		t.Fatalf("unexpected stored skill row: %+v", row)
	}
}

// ─── DeleteProviderKey ───

func TestDeleteProviderKey_NilKeystore(t *testing.T) {
	r := chi.NewRouter()
	r.Delete("/providers/{provider}/key", DeleteProviderKey(nil))

	req := httptest.NewRequest("DELETE", "/providers/openai/key", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
