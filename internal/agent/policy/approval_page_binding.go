package policy

// ApprovalPageBindingPersister is an optional extension of ApprovalPersister
// that persists the sanitized page binding for parked browser approvals (KOP-170).
type ApprovalPageBindingPersister interface {
	SetPageBinding(id, pageBinding string)
}

// SetPageBinding binds an approval request to the sanitized browser page
// (scheme://host/path) observed when the call was parked (KOP-170).
func (m *ApprovalManager) SetPageBinding(id, pageBinding string) {
	if m == nil || id == "" || pageBinding == "" {
		return
	}
	m.mu.Lock()
	if req, ok := m.requests[id]; ok {
		req.PageBinding = pageBinding
	} else {
		// Reconciler hydration path: record the binding even if the in-memory map
		// has not yet seen this request after a daemon restart.
		m.requests[id] = &ApprovalRequest{ID: id, PageBinding: pageBinding}
	}
	p := m.persister
	m.mu.Unlock()
	if bp, ok := p.(ApprovalPageBindingPersister); ok {
		bp.SetPageBinding(id, pageBinding)
	}
}

// PageBinding returns the sanitized browser page bound to approval id, or "".
func (m *ApprovalManager) PageBinding(id string) string {
	if m == nil || id == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req, ok := m.requests[id]; ok {
		return req.PageBinding
	}
	return ""
}
