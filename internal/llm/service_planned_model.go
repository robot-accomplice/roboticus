// Code organization: part of package llm, split from service_complete.go by responsibility (~500-line cap).

package llm

import (
	"context"

	"roboticus/internal/core"
)

// PlannedModel reports the "provider/model" spec the next escalating request on this context would
// be routed to, so a caller that must size something to the serving model (the context budgeter)
// can ask routing instead of guessing from the configured primary. Falls back to the configured
// primary when routing yields nothing, which is what the budgeter used to assume unconditionally.
//
// This is a QUESTION, not a turn: it records no selection and annotates no decision.
// The turn's TOOLS must be supplied, because routing eligibility is tool-gated
// (`requireTools := len(req.Tools) > 0`, router_select.go:176) and the answer changes with them. An
// empty probe is not a cheap approximation, it is a different question: under RoutingModePrimary a
// tool-free probe keeps the local primary eligible and the pin returns it, while the real
// tool-bearing request filters that model out on tool capability and routes to a cloud model with a
// four-times-larger window. The first version of this function probed with an empty Request and
// shipped the defect it was written to fix.
func (s *Service) PlannedModel(ctx context.Context, tools []ToolDef) string {
	if s == nil || s.router == nil {
		return ""
	}
	req := &Request{Tools: tools}
	if override := core.ModelOverrideFromCtx(ctx); override != "" {
		req.Model = override
	}
	if req.Model == "" && !core.NoEscalateFromCtx(ctx) && s.SessionEscalation != nil {
		if sid := core.SessionIDFromCtx(ctx); sid != "" {
			if shouldEsc, suggested := s.SessionEscalation.ShouldEscalate(sid); shouldEsc && suggested != "" {
				req.Model = suggested
			}
		}
	}
	if req.Model == "" {
		req.Model = s.routeModelFor(req)
	}
	if req.Model == "" {
		return s.Primary()
	}
	return req.Model
}
