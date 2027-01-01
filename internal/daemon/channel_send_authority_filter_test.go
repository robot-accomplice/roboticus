package daemon

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

func TestFilterUnauthorizedToolDefs_DropsChannelSendBelowSelfGenerated(t *testing.T) {
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: agenttools.ToolChannelSend}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}

	peerSess := session.New("s-peer", "a", "n")
	peerSess.Authority = core.AuthorityPeer
	peerSess.SecurityClaim = &core.SecurityClaim{Authority: core.AuthorityPeer}

	gotPeer := filterUnauthorizedToolDefs(peerSess, defs)
	if len(gotPeer) != 2 {
		t.Fatalf("peer session defs = %d, want 2 (channel_send dropped)", len(gotPeer))
	}
	for _, d := range gotPeer {
		if d.Function.Name == agenttools.ToolChannelSend {
			t.Fatalf("channel_send must not be advertised on AuthorityPeer turn")
		}
	}

	extSess := session.New("s-ext", "a", "n")
	extSess.Authority = core.AuthorityExternal
	extSess.SecurityClaim = &core.SecurityClaim{Authority: core.AuthorityExternal}
	if gotExt := filterUnauthorizedToolDefs(extSess, defs); len(gotExt) != 0 {
		t.Fatalf("external session defs = %d, want 0 (tools omitted on external turns)", len(gotExt))
	}

	opSess := session.New("s-op", "a", "n")
	opSess.Authority = core.AuthorityOperator
	opSess.SecurityClaim = &core.SecurityClaim{Authority: core.AuthorityOperator}
	gotOp := filterUnauthorizedToolDefs(opSess, defs)
	if len(gotOp) != 3 {
		t.Fatalf("operator session defs = %d, want 3 (channel_send preserved)", len(gotOp))
	}

	unclaimedSess := session.New("s-unclaimed", "a", "n")
	gotUnclaimed := filterUnauthorizedToolDefs(unclaimedSess, defs)
	if len(gotUnclaimed) != 3 {
		t.Fatalf("session without SecurityClaim should not drop defs; got %d, want 3", len(gotUnclaimed))
	}
}

func TestChannelSendDescription_ExplainsReplyIsAutomatic(t *testing.T) {
	tool := &agenttools.ChannelSendTool{}
	desc := tool.Description()
	if !strings.Contains(desc, "Do not call channel_send to reply to the current conversation") {
		t.Fatalf("channel_send description should warn against replying to current conversation; got %q", desc)
	}
}
