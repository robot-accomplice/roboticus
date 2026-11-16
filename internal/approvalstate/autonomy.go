package approvalstate

import "context"

// Autonomy modes. They mirror the values the repository stores. approvalstate does not import
// internal/db, so the strings are repeated here and pinned by the caller's tests.
const (
	ModePropose = "propose"
	ModeShadow  = "shadow"
	ModeAuto    = "auto"
)

// Request is one app action a caller is about to take.
type Request struct {
	AppID, Action string
	Intended      string // JSON description of the act
	// Used only to raise an approval request in propose mode.
	ToolName, ToolInput, SessionID, TimeoutAt string
	RequesterSenderID, RequesterPlatform      string
}

// Outcome of the gate.
type Outcome struct {
	Mode       string
	MayAct     bool
	ApprovalID string // set in propose mode
}

// ApprovalDraft is what the gate asks the caller to file as a pending approval request.
type ApprovalDraft struct {
	ToolName, ToolInput, SessionID, TimeoutAt string
	RequesterSenderID, RequesterPlatform      string
}

// ModeStore is the slice of the autonomy repository the gate needs.
type ModeStore interface {
	Mode(ctx context.Context, appID, action string) (string, error)
	RecordShadow(ctx context.Context, appID, action, intended string) error
}

// ApprovalCreator files a pending approval request and returns the id it minted. The caller's
// repository owns id generation, so this package does not.
type ApprovalCreator interface {
	CreateApproval(ctx context.Context, d ApprovalDraft) (string, error)
}

// Decide gates one app action by its autonomy mode. An empty or unknown mode is treated as
// propose: a mode the gate cannot read must never grant authority to act.
func Decide(ctx context.Context, modes ModeStore, approvals ApprovalCreator, req Request) (Outcome, error) {
	mode, err := modes.Mode(ctx, req.AppID, req.Action)
	if err != nil {
		return Outcome{}, err
	}
	switch mode {
	case ModeAuto:
		return Outcome{Mode: ModeAuto, MayAct: true}, nil
	case ModeShadow:
		if err := modes.RecordShadow(ctx, req.AppID, req.Action, req.Intended); err != nil {
			return Outcome{}, err
		}
		return Outcome{Mode: ModeShadow}, nil
	}
	id, err := approvals.CreateApproval(ctx, ApprovalDraft{
		ToolName: req.ToolName, ToolInput: req.ToolInput, SessionID: req.SessionID, TimeoutAt: req.TimeoutAt,
		RequesterSenderID: req.RequesterSenderID, RequesterPlatform: req.RequesterPlatform,
	})
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Mode: ModePropose, ApprovalID: id}, nil
}
