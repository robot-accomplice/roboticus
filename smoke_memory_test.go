// Code organization: smoke test split by responsibility (~500-line cap).
package main

import "testing"

// TestSmoke_Memory exercises the memory read, search, and maintenance surfaces.
func TestSmoke_Memory(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/memory/working")
	assertStatus(t, resp, 200)
	t.Log("PASS: working memory endpoint")

	resp = get(t, client, base+"/api/memory/episodic")
	assertStatus(t, resp, 200)
	t.Log("PASS: episodic memory endpoint")

	resp = get(t, client, base+"/api/memory/semantic")
	assertStatus(t, resp, 200)
	t.Log("PASS: semantic memory endpoint")

	resp = get(t, client, base+"/api/memory/search?q=test")
	assertStatus(t, resp, 200)
	t.Log("PASS: memory search endpoint")

	resp = post(t, client, base+"/api/memory/consolidate", nil)
	assertStatus(t, resp, 200)
	t.Log("PASS: memory consolidate")

	resp = post(t, client, base+"/api/memory/reindex", nil)
	assertStatus(t, resp, 200)
	t.Log("PASS: memory reindex")

	resp = get(t, client, base+"/api/stats/memory-analytics")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if _, ok := body["period_hours"]; !ok {
		t.Fatal("missing period_hours")
	}
}
