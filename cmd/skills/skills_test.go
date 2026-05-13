package skills

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/cmd/updatecmd"
	"roboticus/internal/db"

	"github.com/spf13/viper"
)

func TestSkillsReadCmds_DoNotUseSkillsAPILoopback(t *testing.T) {
	configureSkillsTestDB(t, seedSkillsRows)

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	output := filepath.Join(t.TempDir(), "skills.tar.gz")
	setSkillsExportOutput(t, output)

	readCmds := []struct {
		name string
		run  func() error
	}{
		{name: "list", run: func() error { return skillsListCmd.RunE(skillsListCmd, nil) }},
		{name: "show", run: func() error { return skillsShowCmd.RunE(skillsShowCmd, []string{"skill-1"}) }},
		{name: "reload", run: func() error { return skillsReloadCmd.RunE(skillsReloadCmd, nil) }},
		{name: "catalog", run: func() error { return skillsCatalogCmd.RunE(skillsCatalogCmd, nil) }},
		{name: "catalog-list", run: func() error { return skillsCatalogListCmd.RunE(skillsCatalogListCmd, nil) }},
		{name: "catalog-activate", run: func() error {
			return skillsCatalogActivateCmd.RunE(skillsCatalogActivateCmd, []string{"disabled-skill"})
		}},
		{name: "export", run: func() error { return skillsExportCmd.RunE(skillsExportCmd, []string{"skill-1"}) }},
	}
	for _, tt := range readCmds {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("skills read commands made %d API call(s), want 0", apiCalls)
	}
}

func TestSkillsReadCmds_LocalStore(t *testing.T) {
	configureSkillsTestDB(t, seedSkillsRows)

	skills, err := readLocalSkills(t.Context())
	if err != nil {
		t.Fatalf("read local skills: %v", err)
	}
	if len(skills) != 2 {
		t.Fatalf("skills len = %d, want 2", len(skills))
	}
	skill, found, err := readLocalSkill(t.Context(), "audit-service")
	if err != nil {
		t.Fatalf("read local skill by name: %v", err)
	}
	if !found || skill.ID != "skill-1" || !skill.Enabled {
		t.Fatalf("unexpected skill by name: found=%v %#v", found, skill)
	}
	catalog, err := readLocalSkillCatalog(t.Context(), "audit")
	if err != nil {
		t.Fatalf("read local skill catalog: %v", err)
	}
	if len(catalog) != 1 || !catalog[0].Installed || catalog[0].Source != "registry" {
		t.Fatalf("unexpected catalog: %#v", catalog)
	}
}

func TestSkillsReloadCmd_LocalStore(t *testing.T) {
	_, skillsDir := configureSkillsTestDB(t, nil)
	raw := []byte("---\nname: reload-skill\ndescription: Reloaded from disk\nversion: 0.2.0\nauthor: test\n---\nReload body")
	if err := os.WriteFile(filepath.Join(skillsDir, "reload-skill.md"), raw, 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}

	result, err := reloadLocalSkills(t.Context())
	if err != nil {
		t.Fatalf("reload local skills: %v", err)
	}
	if result.Count != 1 || result.Loaded[0] != "reload-skill" {
		t.Fatalf("unexpected reload result: %#v", result)
	}
	skill, found, err := readLocalSkill(t.Context(), "reload-skill")
	if err != nil {
		t.Fatalf("read reloaded skill: %v", err)
	}
	if !found || skill.Description != "Reloaded from disk" {
		t.Fatalf("reloaded skill mismatch: found=%v %#v", found, skill)
	}
}

func TestSkillsCatalogInstallCmd_LocalRegistry(t *testing.T) {
	configureSkillsTestDB(t, nil)
	body := "# Web Research\nUse web sources carefully.\n"
	hash := updatecmd.BytesSHA256([]byte(body))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"test","packs":{"providers":{"sha256":"","path":""},"skills":{"sha256":"","path":"skills/","files":{"web-research.md":"` + hash + `"}}}}`))
		case "/skills/web-research.md":
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("ROBOTICUS_REGISTRY_URL", server.URL+"/manifest.json")

	result, err := installLocalCatalogSkills(t.Context(), []string{"web-research"})
	if err != nil {
		t.Fatalf("install catalog skill: %v", err)
	}
	if result["source"] != "registry_skill_pack" {
		t.Fatalf("unexpected install result: %#v", result)
	}
	skill, found, err := readLocalSkill(t.Context(), "web-research")
	if err != nil {
		t.Fatalf("read installed skill: %v", err)
	}
	if !found || !skill.Enabled {
		t.Fatalf("installed skill mismatch: found=%v %#v", found, skill)
	}
}

func TestSkillsExportCmd_LocalStore(t *testing.T) {
	configureSkillsTestDB(t, seedSkillsRows)
	output := filepath.Join(t.TempDir(), "skills.tar.gz")
	setSkillsExportOutput(t, output)

	if err := skillsExportCmd.RunE(skillsExportCmd, []string{"skill-1"}); err != nil {
		t.Fatalf("skills export: %v", err)
	}
	entries := readSkillExportEntries(t, output)
	raw, ok := entries["skill-1.json"]
	if !ok {
		t.Fatalf("export entries missing skill-1.json: %#v", entries)
	}
	var exported map[string]any
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatalf("unmarshal exported skill: %v", err)
	}
	if exported["name"] != "audit-service" {
		t.Fatalf("exported skill name = %v, want audit-service", exported["name"])
	}
}

func TestSkillsCatalogActivateCmd_LocalStore(t *testing.T) {
	configureSkillsTestDB(t, seedSkillsRows)
	data, err := activateLocalCatalogSkills(t.Context(), []string{"disabled-skill"})
	if err != nil {
		t.Fatalf("activate local catalog skill: %v", err)
	}
	if data["source"] != "local_skill_registry" {
		t.Fatalf("unexpected source: %#v", data)
	}
	skill, found, err := readLocalSkill(t.Context(), "disabled-skill")
	if err != nil {
		t.Fatalf("read activated skill: %v", err)
	}
	if !found || !skill.Enabled {
		t.Fatalf("skill not activated: found=%v %#v", found, skill)
	}
}

func configureSkillsTestDB(t *testing.T, seed func(*testing.T, *db.Store)) (string, string) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "skills.db")
	skillsDir := filepath.Join(root, "skills")
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		t.Fatalf("create skills dir: %v", err)
	}
	configureSkillsTestConfig(t, dbPath, skillsDir)

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open skills db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close skills db: %v", err)
	}
	return dbPath, skillsDir
}

func configureSkillsTestConfig(t *testing.T, dbPath, skillsDir string) {
	t.Helper()
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	oldSkillsDir := viper.GetString("skills.directory")

	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	viper.Set("skills.directory", skillsDir)

	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
		viper.Set("skills.directory", oldSkillsDir)
	})
}

func seedSkillsRows(t *testing.T, store *db.Store) {
	t.Helper()
	statements := []string{
		`INSERT INTO skills (id, name, kind, description, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-1', 'audit-service', 'instruction', 'Audit repositories', '/tmp/audit.md', 'hash1', 1, '1.2.3', 'Safe')`,
		`INSERT INTO skills (id, name, kind, description, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-2', 'disabled-skill', 'instruction', NULL, '/tmp/disabled.md', 'hash2', 0, '0.1.0', 'Caution')`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed skills statement failed: %v\n%s", err, stmt)
		}
	}
}

func setSkillsExportOutput(t *testing.T, output string) {
	t.Helper()
	flag := skillsExportCmd.Flags().Lookup("output")
	old := flag.Value.String()
	if err := skillsExportCmd.Flags().Set("output", output); err != nil {
		t.Fatalf("set export output: %v", err)
	}
	t.Cleanup(func() {
		if err := skillsExportCmd.Flags().Set("output", old); err != nil {
			t.Fatalf("restore export output: %v", err)
		}
	})
}

func readSkillExportEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open export: %v", err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("open gzip: %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	entries := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("read tar: %v", err)
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read tar entry %s: %v", hdr.Name, err)
		}
		entries[hdr.Name] = raw
	}
	return entries
}
