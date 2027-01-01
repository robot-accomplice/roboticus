package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func newMockOpenAIServer(t *testing.T, status int, inTok, outTok int, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && hits != nil {
			hits.Add(1)
		}
		if status != http.StatusOK {
			http.Error(w, "upstream error", status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "resp-test",
			"model": "test-model",
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"},
			},
			"usage": map[string]any{
				"prompt_tokens":     inTok,
				"completion_tokens": outTok,
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func seedAgencyCloudCost(t *testing.T, store *db.Store, id, source, tier string, tokensIn, tokensOut int, cost float64, ageModifier string) {
	t.Helper()
	created := "datetime('now')"
	if ageModifier != "" {
		created = "datetime('now', '" + ageModifier + "')"
	}
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, tier, source, created_at)
		 VALUES (?, 'cloud/m', 'cloud', ?, ?, ?, ?, ?, `+created+`)`,
		id, tokensIn, tokensOut, cost, tier, source,
	)
	if err != nil {
		t.Fatalf("seed inference_costs: %v", err)
	}
}

// TestAgencyCloudGuard_RefusesCloudFallbackWhenZeroBudget_AllowsLocal verifies that
// when agency cloud limits are 0 (default), a failing local provider cannot silently
// fall back to a paid cloud provider, while interactive turns still reach cloud.
func TestAgencyCloudGuard_RefusesCloudFallbackWhenZeroBudget_AllowsLocal(t *testing.T) {
	store := testutil.TempStore(t)
	var localHits, cloudHits atomic.Int32
	localSrv := newMockOpenAIServer(t, http.StatusInternalServerError, 0, 0, &localHits)
	cloudSrv := newMockOpenAIServer(t, http.StatusOK, 100, 50, &cloudHits)

	svc, err := NewService(ServiceConfig{
		Primary:   "local/qwen",
		Fallbacks: []string{"cloud/deepseek"},
		Providers: []Provider{
			{Name: "local", URL: localSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: true},
			{Name: "cloud", URL: cloudSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: false, CostPerInputTok: 0.00001, CostPerOutputTok: 0.00002},
		},
		AgencyCloudBudget: AgencyCloudBudget{TokenLimit: 0, CostLimitUSD: 0, WindowHours: 24},
	}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	agencyCtx := WithCostSource(context.Background(), CostSourceAgency, "cand-1")
	_, err = svc.Complete(agencyCtx, &Request{
		Model:    "local/qwen",
		Messages: []Message{{Role: "user", Content: "diagnose"}},
	})
	if err == nil {
		t.Fatal("expected agency cloud fallback to be refused when limits are 0")
	}
	if !errors.Is(err, ErrAgencyCloudBudgetExceeded) {
		t.Fatalf("err = %v, want ErrAgencyCloudBudgetExceeded", err)
	}
	if cloudHits.Load() != 0 {
		t.Fatalf("cloud provider received %d requests, want 0", cloudHits.Load())
	}

	// Interactive turns must NOT be blocked by the agency cloud guard.
	resp, err := svc.Complete(context.Background(), &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("interactive cloud call failed: %v", err)
	}
	if resp.Content != "ok" || cloudHits.Load() != 1 {
		t.Fatalf("interactive call got resp=%q cloudHits=%d, want ok / 1", resp.Content, cloudHits.Load())
	}
}

// TestAgencyCloudGuard_TokenCapTripsAndFiresAutoPause verifies that reaching the
// per-window agency cloud token cap refuses cloud routes, triggers auto-pause,
// and still permits local routes.
func TestAgencyCloudGuard_TokenCapTripsAndFiresAutoPause(t *testing.T) {
	store := testutil.TempStore(t)
	seedAgencyCloudCost(t, store, "a1", CostSourceAgency, "cloud", 600, 500, 0.01, "")

	var cloudHits, localHits atomic.Int32
	cloudSrv := newMockOpenAIServer(t, http.StatusOK, 10, 10, &cloudHits)
	localSrv := newMockOpenAIServer(t, http.StatusOK, 10, 10, &localHits)

	var pausedReason string
	svc, err := NewService(ServiceConfig{
		Primary: "cloud/deepseek",
		Providers: []Provider{
			{Name: "cloud", URL: cloudSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: false, CostPerInputTok: 0.00001, CostPerOutputTok: 0.00002},
			{Name: "local", URL: localSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: true},
		},
		AgencyCloudBudget:           AgencyCloudBudget{TokenLimit: 1000, WindowHours: 24},
		OnAgencyCloudBudgetExceeded: func(reason string) { pausedReason = reason },
	}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	agencyCtx := WithCostSource(context.Background(), CostSourceAgency, "cand-2")
	_, err = svc.Complete(agencyCtx, &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "diagnose"}},
	})
	if !errors.Is(err, ErrAgencyCloudBudgetExceeded) {
		t.Fatalf("err = %v, want ErrAgencyCloudBudgetExceeded", err)
	}
	if cloudHits.Load() != 0 {
		t.Fatalf("cloudHits = %d, want 0", cloudHits.Load())
	}
	if !strings.Contains(pausedReason, "token cap") {
		t.Fatalf("pausedReason = %q, want token cap reason", pausedReason)
	}

	// Local route must still run free even after cloud cap is reached.
	resp, err := svc.Complete(agencyCtx, &Request{
		Model:    "local/qwen",
		Messages: []Message{{Role: "user", Content: "diagnose locally"}},
	})
	if err != nil || resp.Content != "ok" || localHits.Load() != 1 {
		t.Fatalf("local route after cloud cap: err=%v resp=%v localHits=%d", err, resp, localHits.Load())
	}
}

// TestAgencyCloudGuard_CostCapTripsAndIgnoresOldOrLocalSpend verifies USD cost cap
// enforcement, window expiry, and that local agency turns do not consume cloud cap.
func TestAgencyCloudGuard_CostCapTripsAndIgnoresOldOrLocalSpend(t *testing.T) {
	store := testutil.TempStore(t)
	// Old spend outside 1h window and local spend inside window must NOT trip cap.
	seedAgencyCloudCost(t, store, "old-1", CostSourceAgency, "cloud", 50000, 50000, 5.00, "-3 hours")
	seedAgencyCloudCost(t, store, "loc-1", CostSourceAgency, "local", 999999, 999999, 0.0, "")

	var cloudHits atomic.Int32
	cloudSrv := newMockOpenAIServer(t, http.StatusOK, 10, 10, &cloudHits)

	var paused atomic.Int32
	svc, err := NewService(ServiceConfig{
		Primary: "cloud/deepseek",
		Providers: []Provider{
			{Name: "cloud", URL: cloudSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: false, CostPerInputTok: 0.00001, CostPerOutputTok: 0.00002},
		},
		AgencyCloudBudget:           AgencyCloudBudget{CostLimitUSD: 0.50, WindowHours: 1},
		OnAgencyCloudBudgetExceeded: func(string) { paused.Add(1) },
	}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	agencyCtx := WithCostSource(context.Background(), CostSourceAgency, "cand-3")
	if _, err := svc.Complete(agencyCtx, &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "within budget"}},
	}); err != nil {
		t.Fatalf("expected call within 1h window budget to succeed: %v", err)
	}
	if paused.Load() != 0 {
		t.Fatalf("paused = %d, want 0 while under budget", paused.Load())
	}

	// Now seed recent spend over $0.50 and reset budget memo via SetAgencyCloudBudget.
	seedAgencyCloudCost(t, store, "cur-1", CostSourceAgency, "cloud", 100, 100, 0.60, "")
	svc.SetAgencyCloudBudget(AgencyCloudBudget{CostLimitUSD: 0.50, WindowHours: 1})

	_, err = svc.Complete(agencyCtx, &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "over budget"}},
	})
	if !errors.Is(err, ErrAgencyCloudBudgetExceeded) {
		t.Fatalf("err = %v, want ErrAgencyCloudBudgetExceeded", err)
	}
	if paused.Load() != 1 {
		t.Fatalf("paused = %d, want 1", paused.Load())
	}
}

// TestAgencyCloudGuard_CrossingCallPersistsAgencySourceAndAutoPauses verifies both:
// (1) background recordCost preserves CostSourceAgency from caller ctx, and
// (2) a call that crosses the cap triggers auto-pause immediately via noteAgencyCloudSpend.
func TestAgencyCloudGuard_CrossingCallPersistsAgencySourceAndAutoPauses(t *testing.T) {
	store := testutil.TempStore(t)
	bg := core.NewBackgroundWorker(1)
	t.Cleanup(func() { bg.Drain(2 * time.Second) })

	cloudSrv := newMockOpenAIServer(t, http.StatusOK, 800, 400, nil)
	var pausedReason atomic.Value
	svc, err := NewService(ServiceConfig{
		Primary:  "cloud/deepseek",
		BGWorker: bg,
		Providers: []Provider{
			{Name: "cloud", URL: cloudSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: false, CostPerInputTok: 0.00001, CostPerOutputTok: 0.00002},
		},
		AgencyCloudBudget:           AgencyCloudBudget{TokenLimit: 1000, WindowHours: 24},
		OnAgencyCloudBudgetExceeded: func(reason string) { pausedReason.Store(reason) },
	}, store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	agencyCtx := WithCostSource(context.Background(), CostSourceAgency, "cand-cross")
	if _, err := svc.Complete(agencyCtx, &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "crosses cap"}},
	}); err != nil {
		t.Fatalf("first call under budget should complete: %v", err)
	}
	bg.Drain(2 * time.Second)

	// Confirm the row was persisted with source='agency' and job_id='cand-cross'.
	var gotSource, gotJobID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT source, COALESCE(job_id, '') FROM inference_costs LIMIT 1`).Scan(&gotSource, &gotJobID); err != nil {
		t.Fatalf("query inference_costs: %v", err)
	}
	if gotSource != CostSourceAgency || gotJobID != "cand-cross" {
		t.Fatalf("recorded (source, job_id) = (%q, %q), want (%q, %q)", gotSource, gotJobID, CostSourceAgency, "cand-cross")
	}
	if got, _ := pausedReason.Load().(string); !strings.Contains(got, "token cap") {
		t.Fatalf("auto-pause reason = %q, want token cap trigger after crossing call", got)
	}
}

// TestAgencyCloudGuard_FailClosedWhenStoreUnavailable verifies that a positive
// agency cloud cap refuses cloud calls if the store cannot be read.
func TestAgencyCloudGuard_FailClosedWhenStoreUnavailable(t *testing.T) {
	var cloudHits atomic.Int32
	cloudSrv := newMockOpenAIServer(t, http.StatusOK, 10, 10, &cloudHits)
	svc, err := NewService(ServiceConfig{
		Primary: "cloud/deepseek",
		Providers: []Provider{
			{Name: "cloud", URL: cloudSrv.URL, Format: FormatOpenAI, ChatPath: "/v1/chat/completions", IsLocal: false, CostPerInputTok: 0.00001, CostPerOutputTok: 0.00002},
		},
		AgencyCloudBudget: AgencyCloudBudget{TokenLimit: 10000, WindowHours: 24},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	agencyCtx := WithCostSource(context.Background(), CostSourceAgency, "cand-nostore")
	_, err = svc.Complete(agencyCtx, &Request{
		Model:    "cloud/deepseek",
		Messages: []Message{{Role: "user", Content: "no store"}},
	})
	if !errors.Is(err, ErrAgencyCloudBudgetExceeded) {
		t.Fatalf("err = %v, want ErrAgencyCloudBudgetExceeded (fail closed)", err)
	}
	if cloudHits.Load() != 0 {
		t.Fatalf("cloudHits = %d, want 0", cloudHits.Load())
	}
}
