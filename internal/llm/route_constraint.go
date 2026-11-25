package llm

import (
	"fmt"

	"github.com/rs/zerolog/log"
)

// DeclaredRoute is the model route an installed app's operator declared (PM-R74).
// A zero field means "not declared" and puts no constraint on the route.
type DeclaredRoute struct {
	// Route is the declared primary model route. Empty means not declared.
	Route string
	// AcceptHosted is whether project data may reach a hosted model. Nil means not declared.
	AcceptHosted *bool
}

// CheckDeclaredRoute returns an error when the live route breaks the operator's declaration:
// the declared route differs from the primary, or hosted models are refused and the primary
// or a fallback is hosted. isLocal reports whether a model resolves to a local provider; it
// must treat an unknown provider as hosted, so an unresolvable route is refused, not trusted.
func CheckDeclaredRoute(decl DeclaredRoute, primary string, fallbacks []string, isLocal func(string) bool) error {
	if decl.Route != "" && decl.Route != primary {
		return fmt.Errorf("declared model route %q does not match the configured primary %q (PM-R74)", decl.Route, primary)
	}
	if decl.AcceptHosted == nil || *decl.AcceptHosted {
		return nil
	}
	for _, model := range append([]string{primary}, fallbacks...) {
		if !isLocal(model) {
			return fmt.Errorf("model route %q is hosted, but the operator did not accept hosted models (PM-R74)", model)
		}
	}
	return nil
}

// SetDeclaredRoute records the operator's declaration so every request honors it, not only boot.
// Boot checks the configured primary and fallbacks; a per-turn override, the router, or an explicit
// request model can still name a hosted route, and filterDeclaredRoute drops those.
func (s *Service) SetDeclaredRoute(decl DeclaredRoute) {
	s.declaredRoute.Store(&decl)
}

// filterDeclaredRoute drops every hosted route from the chain when the operator refused hosted
// models. An empty result fails closed through the caller's existing no-route error.
func (s *Service) filterDeclaredRoute(chain []providerModel) []providerModel {
	decl := s.declaredRoute.Load()
	if decl == nil || decl.AcceptHosted == nil || *decl.AcceptHosted {
		return chain
	}
	kept := make([]providerModel, 0, len(chain))
	for _, pm := range chain {
		route := pm.provider + "/" + pm.model
		if s.RouteIsLocal(route) {
			kept = append(kept, pm)
			continue
		}
		log.Warn().Str("route", route).Msg("hosted route dropped: the operator did not accept hosted models (PM-R74)")
	}
	return kept
}
