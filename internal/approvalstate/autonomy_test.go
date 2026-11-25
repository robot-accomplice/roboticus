package approvalstate

import (
	"context"
	"testing"
)

type fakeModes struct {
	mode   string
	shadow []string
}

func (f *fakeModes) Mode(context.Context, string, string) (string, error) { return f.mode, nil }
func (f *fakeModes) RecordShadow(_ context.Context, _, _, intended string) error {
	f.shadow = append(f.shadow, intended)
	return nil
}

type fakeApprovals struct{ drafts []ApprovalDraft }

func (f *fakeApprovals) CreateApproval(_ context.Context, d ApprovalDraft) (string, error) {
	f.drafts = append(f.drafts, d)
	return "apr-1", nil
}

var testReq = Request{AppID: "app-1", Action: "close_risk", Intended: `{"risk":"r1"}`, ToolName: "pm.close_risk", ToolInput: `{"risk":"r1"}`, SessionID: "s1"}

// Propose is the safe default: the act waits for a human. Exactly one request, or the operator is
// asked twice, or never.
func TestDecide_ProposeFilesOneApprovalAndBlocks(t *testing.T) {
	modes, appr := &fakeModes{mode: ModePropose}, &fakeApprovals{}
	out, err := Decide(context.Background(), modes, appr, testReq)
	if err != nil || out.MayAct || out.ApprovalID != "apr-1" || out.Mode != ModePropose {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	if len(appr.drafts) != 1 || appr.drafts[0].ToolName != "pm.close_risk" || appr.drafts[0].SessionID != "s1" {
		t.Errorf("drafts = %+v", appr.drafts)
	}
	if len(modes.shadow) != 0 {
		t.Error("propose wrote a shadow row")
	}
}

// Shadow observes without bothering anyone: the intended act is logged for the auditor and no
// approval request reaches the operator's queue.
func TestDecide_ShadowLogsAndRaisesNoApproval(t *testing.T) {
	modes, appr := &fakeModes{mode: ModeShadow}, &fakeApprovals{}
	out, err := Decide(context.Background(), modes, appr, testReq)
	if err != nil || out.MayAct || out.ApprovalID != "" || out.Mode != ModeShadow {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	if len(modes.shadow) != 1 || modes.shadow[0] != testReq.Intended {
		t.Errorf("shadow = %v", modes.shadow)
	}
	if len(appr.drafts) != 0 {
		t.Errorf("shadow raised %d approvals", len(appr.drafts))
	}
}

// Auto is the only mode that lets the act run, and it must leave no side effects of its own.
func TestDecide_AutoActsAndWritesNothing(t *testing.T) {
	modes, appr := &fakeModes{mode: ModeAuto}, &fakeApprovals{}
	out, err := Decide(context.Background(), modes, appr, testReq)
	if err != nil || !out.MayAct || out.Mode != ModeAuto || out.ApprovalID != "" {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	if len(modes.shadow) != 0 || len(appr.drafts) != 0 {
		t.Error("auto wrote state")
	}
}

// Fail closed: a mode the gate cannot understand must never let the act run, whether it is corrupt
// data, a future mode, or empty.
func TestDecide_UnknownOrEmptyModeIsPropose(t *testing.T) {
	for _, m := range []string{"", "yolo", "AUTO"} {
		appr := &fakeApprovals{}
		out, err := Decide(context.Background(), &fakeModes{mode: m}, appr, testReq)
		if err != nil || out.MayAct || out.Mode != ModePropose || len(appr.drafts) != 1 {
			t.Errorf("mode %q: outcome = %+v, drafts = %d, err = %v", m, out, len(appr.drafts), err)
		}
	}
}
