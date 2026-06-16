// Code organization: smoke test split by responsibility (~500-line cap).
package main

import "testing"

// TestSmoke_ModelsAndRouting covers skills, model availability, and routing
// diagnostics/dataset/selections.
func TestSmoke_ModelsAndRouting(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/skills")
	assertStatus(t, resp, 200)
	t.Log("PASS: skills list")

	resp = get(t, client, base+"/api/models/available")
	assertStatus(t, resp, 200)
	t.Log("PASS: models available")

	resp = get(t, client, base+"/api/models/routing-diagnostics")
	assertStatus(t, resp, 200)
	t.Log("PASS: routing diagnostics")

	resp = get(t, client, base+"/api/models/routing-dataset")
	assertStatus(t, resp, 200)
	t.Log("PASS: routing dataset")

	resp = get(t, client, base+"/api/models/selections")
	assertStatus(t, resp, 200)
}

// TestSmoke_MCPAndPlugins covers the MCP server/connection/tool surfaces plus
// plugins.
func TestSmoke_MCPAndPlugins(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/mcp/servers")
	assertStatus(t, resp, 200)
	t.Log("PASS: MCP servers")

	resp = get(t, client, base+"/api/mcp/connections")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if _, ok := body["connections"]; !ok {
		t.Fatal("missing connections")
	}

	resp = get(t, client, base+"/api/mcp/tools")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	if _, ok := body["tools"]; !ok {
		t.Fatal("missing tools")
	}

	resp = get(t, client, base+"/api/plugins")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	if _, ok := body["plugins"]; !ok {
		t.Fatal("missing plugins")
	}

	resp = get(t, client, base+"/api/plugins/tools")
	assertStatus(t, resp, 200)
}

// TestSmoke_ThemesAndDelegations covers theme catalog/active and delegations.
func TestSmoke_ThemesAndDelegations(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/delegations")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if _, ok := body["delegations"]; !ok {
		t.Fatal("missing delegations")
	}

	resp = get(t, client, base+"/api/themes/catalog")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	themes := body["themes"].([]any)
	if len(themes) < 5 {
		t.Errorf("themes = %d, want >= 5", len(themes))
	}

	resp = get(t, client, base+"/api/themes/active")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	if _, ok := body["id"]; !ok {
		t.Fatal("missing id")
	}
}
