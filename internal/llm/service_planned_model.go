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
func (s *Service) PlannedModel(ctx context.Context) string {
	if s == nil || s.router == nil {
		return ""
	}
	req := &Request{}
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
		return s.primary
	}
	return req.Model
}
