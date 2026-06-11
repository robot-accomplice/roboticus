package approvalstate

// Service is the read-only approval projection required by operator surfaces.
type Service interface {
	ListAllJSON() []map[string]any
	ListPendingJSON() []map[string]any
}

// ReadApprovals returns approval requests for REST and websocket surfaces.
func ReadApprovals(svc Service, status string) map[string]any {
	reqs := []map[string]any{}
	if svc != nil {
		if status == "pending" {
			reqs = svc.ListPendingJSON()
		} else {
			reqs = svc.ListAllJSON()
		}
	}
	if reqs == nil {
		reqs = []map[string]any{}
	}
	return map[string]any{"approvals": reqs}
}
