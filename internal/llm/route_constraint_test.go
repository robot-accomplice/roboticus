package llm

import (
	"strings"
	"testing"
)

// localOnly treats the "local/" provider as local and every other provider as hosted.
func localOnly(model string) bool { return strings.HasPrefix(model, "local/") }

// PM-R74: when the operator refuses hosted models, project data must never reach one.
// A hosted primary sends every turn off the machine, so boot must stop.
func TestCheckDeclaredRoute_HostedPrimaryRefusedWhenHostedNotAccepted(t *testing.T) {
	err := CheckDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(false)}, "openai/gpt", nil, localOnly)
	if err == nil || !strings.Contains(err.Error(), "openai/gpt") {
		t.Fatalf("hosted primary with accept_hosted=false must be refused and name the route, got %v", err)
	}
}

// A fallback is also a route the data can take: a hosted fallback leaks data the first time
// the local primary fails, so it is refused the same as a hosted primary.
func TestCheckDeclaredRoute_HostedFallbackRefusedWhenHostedNotAccepted(t *testing.T) {
	err := CheckDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(false)}, "local/qwen", []string{"anthropic/claude"}, localOnly)
	if err == nil || !strings.Contains(err.Error(), "anthropic/claude") {
		t.Fatalf("hosted fallback with accept_hosted=false must be refused, got %v", err)
	}
}

func TestCheckDeclaredRoute_AllLocalPassesWhenHostedNotAccepted(t *testing.T) {
	if err := CheckDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(false)}, "local/qwen", []string{"local/phi"}, localOnly); err != nil {
		t.Fatalf("an all-local route must pass, got %v", err)
	}
}

// The operator accepted hosted models, so a hosted route is the declared intent.
func TestCheckDeclaredRoute_HostedPassesWhenAccepted(t *testing.T) {
	if err := CheckDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(true)}, "openai/gpt", nil, localOnly); err != nil {
		t.Fatalf("hosted route with accept_hosted=true must pass, got %v", err)
	}
}

// The declared route is the operator's statement of where the agent runs. If the live
// primary differs, the declaration is false, and the PM would record a route it does not use.
func TestCheckDeclaredRoute_DeclaredRouteMustMatchPrimary(t *testing.T) {
	err := CheckDeclaredRoute(DeclaredRoute{Route: "local/qwen"}, "local/phi", nil, localOnly)
	if err == nil || !strings.Contains(err.Error(), "local/qwen") || !strings.Contains(err.Error(), "local/phi") {
		t.Fatalf("a declared route that differs from the primary must be refused and name both, got %v", err)
	}
	if err := CheckDeclaredRoute(DeclaredRoute{Route: "local/phi"}, "local/phi", nil, localOnly); err != nil {
		t.Fatalf("a matching declared route must pass, got %v", err)
	}
}

// No declaration means no constraint: an app that declares nothing keeps today's behaviour.
func TestCheckDeclaredRoute_UndeclaredIsUnconstrained(t *testing.T) {
	if err := CheckDeclaredRoute(DeclaredRoute{}, "openai/gpt", []string{"anthropic/claude"}, localOnly); err != nil {
		t.Fatalf("no declaration must not constrain the route, got %v", err)
	}
}

func chainRoutes(chain []providerModel) []string {
	routes := make([]string, 0, len(chain))
	for _, pm := range chain {
		routes = append(routes, pm.provider+"/"+pm.model)
	}
	return routes
}

// Boot checks only the configured primary and fallbacks. A per-turn override names its model in
// req.Model, so without a per-request filter a hosted override would carry project data off the
// machine after the operator refused hosted models.
func TestFilterDeclaredRoute_HostedRequestModelDroppedWhenHostedNotAccepted(t *testing.T) {
	svc := twoProviderService(t, "ollama", []string{"ollama/qwen"})
	svc.SetDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(false)})

	chain, err := svc.buildProviderChain(&Request{Model: "openai/gpt"})
	if err != nil {
		t.Fatalf("buildProviderChain: %v", err)
	}
	if got := strings.Join(chainRoutes(chain), ","); got != "ollama/qwen" {
		t.Fatalf("complete chain must keep only the local route, got %q", got)
	}
	if got := strings.Join(chainRoutes(svc.buildStreamChain(&Request{Model: "openai/gpt"})), ","); got != "ollama/qwen" {
		t.Fatalf("stream chain must keep only the local route, got %q", got)
	}
}

// A measurement request names one route and never falls back. If that route is hosted and refused,
// the request must fail, not run on the hosted model.
func TestFilterDeclaredRoute_HostedNoEscalateFailsWhenHostedNotAccepted(t *testing.T) {
	svc := twoProviderService(t, "ollama", nil)
	svc.SetDeclaredRoute(DeclaredRoute{AcceptHosted: boolPtr(false)})

	if chain, err := svc.buildProviderChain(&Request{Model: "openai/gpt", NoEscalate: true}); err == nil {
		t.Fatalf("a refused hosted route must fail, got chain %v", chainRoutes(chain))
	}
}

// No declaration, or hosted accepted, keeps today's routing: the filter must not drop hosted routes.
func TestFilterDeclaredRoute_HostedKeptWhenUndeclaredOrAccepted(t *testing.T) {
	for name, decl := range map[string]*DeclaredRoute{
		"undeclared": nil,
		"accepted":   {AcceptHosted: boolPtr(true)},
	} {
		svc := twoProviderService(t, "ollama", nil)
		if decl != nil {
			svc.SetDeclaredRoute(*decl)
		}
		chain, err := svc.buildProviderChain(&Request{Model: "openai/gpt"})
		if err != nil {
			t.Fatalf("%s: buildProviderChain: %v", name, err)
		}
		if got := strings.Join(chainRoutes(chain), ","); got != "openai/gpt" {
			t.Fatalf("%s: hosted route must be kept, got %q", name, got)
		}
	}
}
