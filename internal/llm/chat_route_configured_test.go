package llm

import "testing"

// The dashboard's first-run checklist marks "Set up an AI model" done from
// ChatRouteConfigured. A wrong true tells a new user that chat will work when every
// configured route will fail authentication; a wrong false hides a working setup.
// The rule is the router's own: the configured primary and fallbacks, and a provider
// that is registered and can authenticate (local and x402 need no key).
func TestChatRouteConfigured(t *testing.T) {
	keys := map[string]string{"openai_api_key": "sk-test"}
	defer WithKeyResolver(func(ref string) string { return keys[ref] })()

	cases := []struct {
		name      string
		providers []Provider
		primary   string
		fallbacks []string
		want      bool
	}{
		{"no routes configured", []Provider{{Name: "openai"}}, "", nil, false},
		{"hosted primary without a key", []Provider{{Name: "deepseek"}}, "deepseek/deepseek-chat", nil, false},
		{"hosted primary with a key", []Provider{{Name: "openai"}}, "openai/gpt-4o-mini", nil, true},
		{"local primary needs no key", []Provider{{Name: "bundled-llama.cpp", IsLocal: true}}, "bundled-llama.cpp/bundled-local", nil, true},
		{"x402 primary needs no key", []Provider{{Name: "venice", X402Enabled: true}}, "venice/any", nil, true},
		{"keyless primary, keyed fallback", []Provider{{Name: "deepseek"}, {Name: "openai"}}, "deepseek/deepseek-chat", []string{"openai/gpt-4o-mini"}, true},
		{"route names an unregistered provider", []Provider{{Name: "openai"}}, "missing/model", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, err := NewService(ServiceConfig{Providers: c.providers, Primary: c.primary, Fallbacks: c.fallbacks}, nil)
			if err != nil {
				t.Fatalf("new service: %v", err)
			}
			if got := svc.ChatRouteConfigured(); got != c.want {
				t.Errorf("ChatRouteConfigured() = %v, want %v", got, c.want)
			}
		})
	}
}
