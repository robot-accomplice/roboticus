package pipeline

import "context"

// pendingActionTopicDivergesFn builds the divergence checker the short-followup
// stage injects into contextualizeShortFollowup. Returns nil when no semantic
// classifier is available, so the gate fails safe to the original resume path.
func (p *Pipeline) pendingActionTopicDivergesFn(ctx context.Context) func(content, pendingSubject string) bool {
	if p == nil || p.classifiers.Guard == nil {
		return nil
	}
	return func(content, pendingSubject string) bool {
		return p.classifiers.Guard.PendingActionTopicDiverges(ctx, content, pendingSubject)
	}
}
