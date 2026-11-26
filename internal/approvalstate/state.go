package approvalstate

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
)

// Service is the read-only approval projection required by operator surfaces, plus the one write
// that refills it. RestorePendingApproval is on this interface and not on an optional one: a type
// assertion that silently missed would put the empty-queue defect back with no signal.
type Service interface {
	ListAllJSON() []map[string]any
	ListPendingJSON() []map[string]any
	RestorePendingApproval(p PendingApproval)
}

// PendingApproval is one row of the durable pending queue, in the only terms this package needs.
// approvaldb maps the db row type to this one, so approvalstate and db never import each other.
type PendingApproval struct {
	ID, ToolName, ToolInput, SessionID   string
	RequesterSenderID, RequesterPlatform string
	TimeoutAt                            time.Time
}

// PendingSource reads the durable pending queue. The database is the source of truth; the
// in-memory projection is a cache of it.
type PendingSource interface {
	ListPendingApprovals(ctx context.Context) ([]PendingApproval, error)
}

// ReadApprovals returns approval requests for REST and websocket surfaces.
//
// IT REHYDRATES FIRST. The in-memory projection is empty after a restart, so a read of the
// projection alone showed an empty queue while live rows counted down to timeout in the database.
// The operator was told there was nothing to decide. The chat decision path already read the
// database and restored the rows before it acted; this is the same read, in the one function both
// the REST route and the websocket snapshot call.
//
// Rehydration is idempotent. RestorePendingApproval keeps a live entry and never overwrites a warm
// request, so reading often cannot clobber a request a turn is waiting on.
//
// A nil source skips the refill and projects what is in memory. That is the test and no-store case,
// not a silent failure: a read error is logged and the projection is still returned, because half a
// queue is better than no answer to the operator.
func ReadApprovals(ctx context.Context, svc Service, src PendingSource, status string) map[string]any {
	rehydratePending(ctx, svc, src)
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

func rehydratePending(ctx context.Context, svc Service, src PendingSource) {
	if svc == nil || src == nil {
		return
	}
	rows, err := src.ListPendingApprovals(ctx)
	if err != nil {
		log.Error().Err(err).Msg("approvals: could not read the pending queue; showing memory only")
		return
	}
	for _, row := range rows {
		svc.RestorePendingApproval(row)
	}
}
