package llm

import (
	"fmt"
	"testing"
)

// RouteServedByLocalChatHost replaces a name gate that failed in production. The gate asked
// whether the route spec started with "bundled-llama.cpp/"; vince and arnold both declare the
// sidecar as [providers.local-qwen], so it read false on every turn and the sidecar's real
// --ctx-size never reached the budgeter.
//
// These cases pin the property that failure needed: the answer must follow the ENDPOINT, so an
// operator may name the provider anything and still be recognized, while a provider that merely
// LOOKS bundled but points elsewhere must not be.
func TestRouteServedByLocalChatHost(t *testing.T) {
	port := SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
	svc := &Service{providers: map[string]*Client{
		// The production naming. This is the case the old gate got wrong.
		"local-qwen": {provider: &Provider{URL: SidecarBaseURL(port)}},
		// Loopback spelled differently. The operator writes this by hand and all three
		// spellings reach the same listener, so all three must answer the same.
		"localhost-name": {provider: &Provider{URL: fmt.Sprintf("http://localhost:%d/v1", port)}},
		"ipv6-name":      {provider: &Provider{URL: fmt.Sprintf("http://[::1]:%d", port)}},
		// Loopback, but NOT the chat sidecar's port: a different local server, such as the
		// embedder. Borrowing the chat window for it would size requests the embedder
		// never agreed to.
		"other-local": {provider: &Provider{URL: SidecarBaseURL(port + 1)}},
		// A remote host. The name is irrelevant; the endpoint decides.
		"remote": {provider: &Provider{URL: "https://api.example.com/v1"}},
		// The inverse of the production defect: a provider NAMED like the bundled route
		// that in fact points at a remote host. A name gate would say yes here and clamp
		// a cloud route to the local sidecar's window.
		SidecarChatProviderName: {provider: &Provider{URL: "https://api.example.com/v1"}},
		"no-url":                {provider: &Provider{URL: ""}},
	}}

	cases := []struct {
		route string
		want  bool
	}{
		{"local-qwen/gemma-4-12b-it-qat-q4_0.gguf", true},
		{"localhost-name/any-model", true},
		{"ipv6-name/any-model", true},
		{"other-local/any-model", false},
		{"remote/any-model", false},
		{SidecarChatProviderName + "/qwen2.5-7b-instruct-q4_k_m.gguf", false},
		{"no-url/any-model", false},
		{"unregistered-provider/any-model", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.route, func(t *testing.T) {
			if got := svc.RouteServedByLocalChatHost(tc.route); got != tc.want {
				t.Fatalf("RouteServedByLocalChatHost(%q) = %v, want %v", tc.route, got, tc.want)
			}
		})
	}
}
