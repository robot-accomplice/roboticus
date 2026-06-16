// Code organization: smoke test split by responsibility (~500-line cap).
package main

import "testing"

// TestSmoke_ConfigAndWallet covers config + wallet read surfaces.
func TestSmoke_ConfigAndWallet(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/config")
	assertStatus(t, resp, 200)
	t.Log("PASS: config get")

	resp = get(t, client, base+"/api/config/capabilities")
	assertStatus(t, resp, 200)
	t.Log("PASS: config capabilities")

	resp = get(t, client, base+"/api/wallet/balance")
	assertStatus(t, resp, 200)
	t.Log("PASS: wallet balance")

	resp = get(t, client, base+"/api/wallet/address")
	assertStatus(t, resp, 200)
	t.Log("PASS: wallet address")

	resp = get(t, client, base+"/api/keystore/status")
	assertStatus(t, resp, 200)
	t.Log("PASS: keystore status")
}

// TestSmoke_ChannelsAndRoster covers channels, dead-letter queue, subagents,
// roster, and workspace surfaces.
func TestSmoke_ChannelsAndRoster(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/channels/status")
	assertStatus(t, resp, 200)
	t.Log("PASS: channels status")

	resp = get(t, client, base+"/api/channels/dead-letter")
	assertStatus(t, resp, 200)
	t.Log("PASS: dead letter queue")

	resp = get(t, client, base+"/api/subagents")
	assertStatus(t, resp, 200)
	t.Log("PASS: subagents list")

	resp = get(t, client, base+"/api/roster")
	assertStatus(t, resp, 200)
	t.Log("PASS: roster")

	resp = get(t, client, base+"/api/workspace/state")
	assertStatus(t, resp, 200)
	t.Log("PASS: workspace state")

	resp = get(t, client, base+"/api/workspace/tasks")
	assertStatus(t, resp, 200)
	t.Log("PASS: workspace tasks")
}

// TestSmoke_Runtime covers the runtime device/MCP surfaces.
func TestSmoke_Runtime(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/runtime/devices")
	assertStatus(t, resp, 200)
	t.Log("PASS: runtime devices")

	resp = get(t, client, base+"/api/runtime/mcp")
	assertStatus(t, resp, 200)
	t.Log("PASS: runtime MCP")
}
