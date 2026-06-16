package llm

import (
	"testing"
)

// ---------------------------------------------------------------------------
// InferenceTier.String (tiered.go:18 — 0%)
// ---------------------------------------------------------------------------

func TestInferenceTier_String(t *testing.T) {
	tests := []struct {
		tier InferenceTier
		want string
	}{
		{TierCache, "cache"},
		{TierLocal, "local"},
		{TierCloud, "cloud"},
		{InferenceTier(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.tier.String(); got != tt.want {
			t.Errorf("InferenceTier(%d).String() = %q, want %q", tt.tier, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Router.SetOverride / ClearOverride (router.go:70,77 — 0%)
// ---------------------------------------------------------------------------

func TestRouter_SetOverride_ClearOverride(t *testing.T) {
	r := NewRouter([]RouteTarget{
		{Model: "gpt-4", Provider: "openai", Cost: 0.03},
		{Model: "llama3", Provider: "ollama", IsLocal: true, Cost: 0.0},
	}, RouterConfig{})

	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}

	// Without override, normal routing applies.
	normal := r.Select(req)
	if normal.Model == "" {
		t.Fatal("Select should return a model")
	}

	// Set override to a known target.
	r.SetOverride("llama3")
	got := r.Select(req)
	if got.Model != "llama3" {
		t.Errorf("after SetOverride(llama3), Select returned %q", got.Model)
	}

	// Set override to an unknown model — should still return it.
	r.SetOverride("unknown-model")
	got = r.Select(req)
	if got.Model != "unknown-model" {
		t.Errorf("after SetOverride(unknown-model), Select returned %q", got.Model)
	}

	// Clear override — normal routing resumes.
	r.ClearOverride()
	cleared := r.Select(req)
	// Should no longer be forced to unknown-model.
	if cleared.Model == "unknown-model" {
		t.Error("ClearOverride did not restore normal routing")
	}
}

// ---------------------------------------------------------------------------
// ModelSpecForTarget (service.go:427 — 40%)
// ---------------------------------------------------------------------------

func TestModelSpecForTarget(t *testing.T) {
	tests := []struct {
		target RouteTarget
		want   string
	}{
		{RouteTarget{Provider: "openai", Model: "gpt-4"}, "openai/gpt-4"},
		{RouteTarget{Provider: "openai", Model: "openai/gpt-4"}, "openai/gpt-4"}, // already has slash
		{RouteTarget{Provider: "openrouter", Model: "openai/gpt-4o-mini"}, "openrouter/openai/gpt-4o-mini"},
		{RouteTarget{Provider: "openrouter", Model: "openrouter/openai/gpt-4o-mini"}, "openrouter/openai/gpt-4o-mini"},
		{RouteTarget{Provider: "", Model: "gpt-4"}, "gpt-4"},
		{RouteTarget{Provider: "openai", Model: ""}, "openai"},
		{RouteTarget{Provider: "", Model: ""}, ""},
	}
	for _, tt := range tests {
		got := ModelSpecForTarget(tt.target)
		if got != tt.want {
			t.Errorf("ModelSpecForTarget(%+v) = %q, want %q", tt.target, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Service.Router() (service.go:466 — 0%)
// ---------------------------------------------------------------------------

func TestService_Router(t *testing.T) {
	svc, _ := NewService(ServiceConfig{}, nil)
	r := svc.Router()
	if r == nil {
		t.Fatal("Router() returned nil")
	}
}

// ---------------------------------------------------------------------------
// Service.ResetBreaker / ForceOpenBreaker (service.go:447,457 — 0%)
// ---------------------------------------------------------------------------

func TestService_ResetBreaker(t *testing.T) {
	svc, _ := NewService(ServiceConfig{
		Providers: []Provider{{Name: "test-p", URL: "http://test", Format: FormatOpenAI, IsLocal: true}},
	}, nil)

	// Unknown provider should error.
	if err := svc.ResetBreaker("nonexistent"); err == nil {
		t.Error("expected error for unknown provider")
	}

	// Known provider should succeed.
	if err := svc.ResetBreaker("test-p"); err != nil {
		t.Errorf("ResetBreaker: %v", err)
	}
}

func TestService_ForceOpenBreaker(t *testing.T) {
	svc, _ := NewService(ServiceConfig{
		Providers: []Provider{{Name: "test-p", URL: "http://test", Format: FormatOpenAI, IsLocal: true}},
	}, nil)

	// Unknown provider should error.
	if err := svc.ForceOpenBreaker("nonexistent"); err == nil {
		t.Error("expected error for unknown provider")
	}

	// Known provider should succeed.
	if err := svc.ForceOpenBreaker("test-p"); err != nil {
		t.Errorf("ForceOpenBreaker: %v", err)
	}

	// After force open, breaker should be forced open.
	cb := svc.breakers.Get("test-p")
	if !cb.IsForcedOpen() {
		t.Error("breaker should be forced open")
	}
}

// ---------------------------------------------------------------------------
// Service.Status with providers (service.go:472 — 60%)
// ---------------------------------------------------------------------------

func TestService_Status_WithProviders(t *testing.T) {
	svc, _ := NewService(ServiceConfig{
		Providers: []Provider{
			{Name: "local", URL: "http://local", Format: FormatOllama, IsLocal: true},
			{Name: "cloud", URL: "http://cloud", Format: FormatOpenAI},
		},
	}, nil)

	statuses := svc.Status()
	if len(statuses) != 2 {
		t.Fatalf("expected 2 statuses, got %d", len(statuses))
	}

	foundLocal, foundCloud := false, false
	for _, s := range statuses {
		if s.Name == "local" && s.IsLocal && s.Format == FormatOllama {
			foundLocal = true
		}
		if s.Name == "cloud" && !s.IsLocal && s.Format == FormatOpenAI {
			foundCloud = true
		}
	}
	if !foundLocal {
		t.Error("missing local provider in status")
	}
	if !foundCloud {
		t.Error("missing cloud provider in status")
	}
}
