// Code organization: smoke test split by responsibility (~500-line cap).
package main

import "testing"

// TestSmoke_Stats covers the stats surfaces (costs/cache/efficiency and the
// v0.11.3 additions).
func TestSmoke_Stats(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/stats/costs")
	assertStatus(t, resp, 200)
	t.Log("PASS: stats costs")

	resp = get(t, client, base+"/api/stats/cache")
	assertStatus(t, resp, 200)
	t.Log("PASS: stats cache")

	resp = get(t, client, base+"/api/stats/efficiency")
	assertStatus(t, resp, 200)
	t.Log("PASS: stats efficiency")

	resp = get(t, client, base+"/api/stats/throttle")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if _, ok := body["total_events"]; !ok {
		t.Fatal("missing total_events")
	}

	resp = get(t, client, base+"/api/stats/escalation")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/stats/timeseries")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/stats/transactions")
	assertStatus(t, resp, 200)

	resp = get(t, client, base+"/api/stats/capacity")
	assertStatus(t, resp, 200)
}

// TestSmoke_Traces covers trace listing/search.
func TestSmoke_Traces(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/traces/search")
	assertStatus(t, resp, 200)
	t.Log("PASS: traces search")

	resp = get(t, client, base+"/api/traces")
	assertStatus(t, resp, 200)
	body := readJSON(t, resp)
	if _, ok := body["traces"]; !ok {
		t.Fatal("missing traces")
	}
}

// TestSmoke_BreakerAndRecommendations covers breaker status, recommendations,
// and the admin task-event trail.
func TestSmoke_BreakerAndRecommendations(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	resp := get(t, client, base+"/api/breaker/status")
	assertStatus(t, resp, 200)
	t.Log("PASS: breaker status")

	resp = get(t, client, base+"/api/recommendations")
	assertStatus(t, resp, 200)
	t.Log("PASS: recommendations")

	resp = get(t, client, base+"/api/admin/task-events")
	assertStatus(t, resp, 200)
	t.Log("PASS: task events")
}
