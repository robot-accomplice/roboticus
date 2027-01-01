// Code organization: part of package llm, split by responsibility (~500-line cap).
//
// ROUTE IDENTITY BY ENDPOINT, NOT BY NAME. One predicate lives here: "is this route served by
// this process's own bundled chat sidecar?" It is answered from the provider's registered URL.
package llm

import (
	"net/url"
	"strconv"
	"strings"

	"roboticus/internal/core"
)

// providerURLForRoute returns the registered base URL of the provider serving a
// "provider/model" route spec, or "" when the route names no registered provider.
//
// Same lookup shape as RouteIsLocal: the route's provider prefix indexes the registry and the
// answer is read off the registered *Provider. Nothing is parsed out of the name itself.
func (s *Service) providerURLForRoute(routeSpec string) string {
	if s == nil {
		return ""
	}
	provider := routeSpec
	if i := strings.Index(routeSpec, "/"); i >= 0 {
		provider = routeSpec[:i]
	}
	if client, ok := s.providers[provider]; ok && client != nil && client.provider != nil {
		return client.provider.URL
	}
	return ""
}

// loopbackPort returns the port of rawURL when rawURL names a LOOPBACK host, else ok=false.
//
// The loopback aliases are folded together on purpose. The operator writes the provider URL by
// hand, and 127.0.0.1, ::1 and localhost all reach the same listener: treating them as different
// endpoints would reintroduce a spelling-sensitive comparison, which is the defect this file
// exists to remove.
func loopbackPort(rawURL string) (int, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return 0, false
	}
	switch u.Hostname() {
	case "127.0.0.1", "::1", "localhost":
	default:
		return 0, false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 {
		return 0, false
	}
	return port, true
}

// RouteServedByLocalChatHost reports whether a "provider/model" route spec is served by THIS
// process's bundled llama.cpp chat sidecar, whatever the provider is named.
//
// It asks WHERE the request goes. The predicate it replaces for context sizing,
// IsBundledChatRoute, asked what the provider is CALLED: strings.HasPrefix(route,
// "bundled-llama.cpp/"). That gate read false in production, because vince and arnold both
// declare the sidecar as [providers.local-qwen]. The sidecar's real --ctx-size (16384 on both)
// therefore never reached the budgeter, and the static model table sized the window from the
// model token instead: 8192 for gemma on a 16384 server (half the window thrown away) and 32768
// for qwen on the same 16384 server (completion budgets the server cannot honor). Recorded over
// 1,149 turns on the two hosts, 2026-11-17 to 2026-11-20.
//
// The defect is one level older than that. IsBundledChatRoute's own comment records that the
// match used to key on the MODEL token and silently disabled the clamp when the token changed;
// the fix moved the string match to the provider name, which only moved the breakage. A name is
// not a fact about routing. The endpoint is: the sidecar registers its provider URL as
// SidecarBaseURL(port), so a URL that resolves to that loopback port IS the sidecar, under any
// provider name an operator chooses.
func (s *Service) RouteServedByLocalChatHost(routeSpec string) bool {
	if s == nil {
		return false
	}
	routePort, ok := loopbackPort(s.providerURLForRoute(routeSpec))
	if !ok {
		return false
	}
	return routePort == SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
}

// RouteServedByChatSidecar is RouteServedByLocalChatHost for a caller that holds a config but no
// Service: boot preflight (which runs before the Service registers anything) and /status. It
// resolves the route's provider URL from cfg.Providers and compares its loopback port with the
// chat sidecar's (KOP-418).
//
// The bundled provider is the one name that identifies itself. ProvidersFromConfig injects it at
// SidecarBaseURL, so it has no cfg.Providers entry. A cfg entry that takes that name is resolved by
// its URL like any other, so a bundled-looking name that points elsewhere is not the sidecar.
func RouteServedByChatSidecar(cfg *core.Config, routeSpec string) bool {
	provider, _ := splitModelSpec(strings.TrimSpace(routeSpec))
	if provider == "" {
		return false
	}
	var prov core.ProviderConfig
	var declared bool
	if cfg != nil {
		prov, declared = cfg.Providers[provider]
	}
	if !declared {
		return provider == SidecarChatProviderName
	}
	port, ok := loopbackPort(prov.URL)
	return ok && port == SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
}
