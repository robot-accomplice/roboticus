package routes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
)

func TestGetConfigSchema(t *testing.T) {
	cfg := core.DefaultConfig()
	fields := fetchConfigSchemaFields(t, &cfg)

	sections := assertSchemaSections(t, fields)

	agentName := requireSchemaField(t, fields, "agent.name")
	if agentName.Type != "string" {
		t.Errorf("agent.name type = %q, want string", agentName.Type)
	}
	if agentName.Section != "agent" {
		t.Errorf("agent.name section = %q, want agent", agentName.Section)
	}
	if agentName.Default != "roboticus" {
		t.Errorf("agent.name default = %v, want roboticus", agentName.Default)
	}

	// Verify enum fields.
	logLevel := requireSchemaField(t, fields, "agent.log_level")
	if len(logLevel.Enum) == 0 {
		t.Error("expected agent.log_level to have enum values")
	}

	autonomyLevel := requireSchemaField(t, fields, "agency.autonomy_level")
	if autonomyLevel.Default != core.AutonomyLevelAlwaysAsk {
		t.Errorf("agency.autonomy_level default = %v, want %q", autonomyLevel.Default, core.AutonomyLevelAlwaysAsk)
	}
	if len(autonomyLevel.Enum) == 0 {
		t.Fatal("expected agency.autonomy_level to expose enum values")
	}
	if autonomyLevel.Description == "" {
		t.Fatal("expected agency.autonomy_level to have a description")
	}
	cloudTokenLimit := requireSchemaField(t, fields, "agency.cloud_token_daily_limit")
	if cloudTokenLimit.Default != float64(0) {
		t.Errorf("agency.cloud_token_daily_limit default = %v, want 0", cloudTokenLimit.Default)
	}
	if cloudTokenLimit.Description == "" {
		t.Fatal("expected agency.cloud_token_daily_limit to have a description")
	}
	mechanicRetention := requireSchemaField(t, fields, "mechanic.quarantine_retention_days")
	if mechanicRetention.Default != float64(core.DefaultMechanicQuarantineRetentionDays) {
		t.Errorf("mechanic.quarantine_retention_days default = %v, want %d", mechanicRetention.Default, core.DefaultMechanicQuarantineRetentionDays)
	}
	if mechanicRetention.Description == "" {
		t.Fatal("expected mechanic.quarantine_retention_days to have a description")
	}

	// Verify immutable fields.
	serverPort := requireSchemaField(t, fields, "server.port")
	if !serverPort.Immutable {
		t.Error("expected server.port to be immutable")
	}
	if serverPort.Type != "integer" {
		t.Errorf("server.port type = %q, want integer", serverPort.Type)
	}

	// Verify nested struct fields use dot notation.
	routingMode := requireSchemaField(t, fields, "models.routing.mode")
	if routingMode.Section != "models" {
		t.Errorf("models.routing.mode section = %q, want models", routingMode.Section)
	}
	if len(routingMode.Enum) == 0 {
		t.Error("expected models.routing.mode to have enum values")
	}
	for _, value := range routingMode.Enum {
		if value == "round_robin" || value == "cost_aware" || value == "local_first" {
			t.Fatalf("models.routing.mode advertised invalid core mode %q", value)
		}
	}

	modelPolicy := requireSchemaField(t, fields, "models.policy")
	if len(modelPolicy.Properties["state"].Enum) == 0 {
		t.Fatal("expected models.policy.state to expose enum metadata")
	}
	if len(modelPolicy.Properties["primary_reason_code"].Enum) == 0 {
		t.Fatal("expected models.policy.primary_reason_code to expose enum metadata")
	}
	if len(modelPolicy.Properties["reason_codes"].ItemEnum) == 0 {
		t.Fatal("expected models.policy.reason_codes to expose item enum metadata")
	}
	if modelPolicy.Properties["source"].Description == "" {
		t.Fatal("expected models.policy.source to include explanatory metadata")
	}

	// Verify current == default when using DefaultConfig.
	if agentName.Current != agentName.Default {
		t.Errorf("agent.name current (%v) != default (%v) for DefaultConfig", agentName.Current, agentName.Default)
	}

	// Verify boolean type.
	cacheEnabled := requireSchemaField(t, fields, "cache.prompt_compression")
	if cacheEnabled.Type != "boolean" {
		t.Errorf("cache.prompt_compression type = %q, want boolean", cacheEnabled.Type)
	}

	// Verify float type.
	hybridWeight := requireSchemaField(t, fields, "memory.hybrid_weight_override")
	if hybridWeight.Type != "float" {
		t.Errorf("memory.hybrid_weight_override type = %q, want float", hybridWeight.Type)
	}

	// Verify descriptions exist for fields with known descriptions.
	if agentName.Description == "" {
		t.Error("expected agent.name to have a description")
	}

	t.Logf("schema returned %d fields across %d sections", len(fields), len(sections))
}

// fetchConfigSchemaFields issues GET /api/config/schema against the handler for
// cfg and returns the decoded, non-empty field list.
func fetchConfigSchemaFields(t *testing.T, cfg *core.Config) []SchemaField {
	t.Helper()
	handler := GetConfigSchema(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/config/schema", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var result struct {
		Fields []SchemaField `json:"fields"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if len(result.Fields) == 0 {
		t.Fatal("expected non-empty fields list")
	}
	return result.Fields
}

// assertSchemaSections verifies the schema spans the expected config sections and
// returns the set of sections seen.
func assertSchemaSections(t *testing.T, fields []SchemaField) map[string]bool {
	t.Helper()
	sections := map[string]bool{}
	for _, f := range fields {
		sections[f.Section] = true
	}
	expectedSections := []string{"agent", "agency", "server", "models", "mechanic", "memory", "cache", "security", "wallet", "session"}
	for _, s := range expectedSections {
		if !sections[s] {
			t.Errorf("expected section %q in schema fields", s)
		}
	}
	return sections
}

// requireSchemaField returns the schema field with the given dotted name, failing
// the test if it is absent.
func requireSchemaField(t *testing.T, fields []SchemaField, name string) *SchemaField {
	t.Helper()
	for i := range fields {
		if fields[i].Name == name {
			return &fields[i]
		}
	}
	t.Fatalf("expected %s field in schema", name)
	return nil
}

func TestGetConfigSchema_CurrentDiffersFromDefault(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agent.Name = "custom-agent"
	cfg.Server.Port = 9999

	handler := GetConfigSchema(&cfg)
	req := httptest.NewRequest(http.MethodGet, "/api/config/schema", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	var result struct {
		Fields []SchemaField `json:"fields"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	for _, f := range result.Fields {
		if f.Name == "agent.name" {
			if f.Current != "custom-agent" {
				t.Errorf("agent.name current = %v, want custom-agent", f.Current)
			}
			if f.Default != "roboticus" {
				t.Errorf("agent.name default = %v, want roboticus", f.Default)
			}
		}
		if f.Name == "server.port" {
			// JSON numbers unmarshal as float64.
			if cur, ok := f.Current.(float64); !ok || int(cur) != 9999 {
				// Direct reflect gives int.
				if cur, ok := f.Current.(int); !ok || cur != 9999 {
					t.Errorf("server.port current = %v, want 9999", f.Current)
				}
			}
		}
	}
}
