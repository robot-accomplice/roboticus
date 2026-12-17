package botcmd

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/internal/session"
)

// Only the operator answers the agent's proposals; a requester's /accept must not decide one.
func TestIdeaCommands_NeedOperatorAndPassIDAndReason(t *testing.T) {
	h := NewBotCommandHandler(nil, nil)
	var got [3]string
	h.SetAgencyChat(AgencyChat{IdeaDecider: func(_ context.Context, id, decision, reason string) error {
		got = [3]string{id, decision, reason}
		return nil
	}})
	peer := session.New("s1", "agent-1", "peer")
	peer.Authority = core.AuthorityPeer
	if reply, _ := h.TryHandle(context.Background(), "/accept 1a2b3c4d", peer); got[0] != "" || !strings.Contains(reply.Content, "requires") {
		t.Fatalf("peer decided an idea: %v (%s)", got, reply.Content)
	}
	op := session.New("s2", "agent-1", "operator")
	op.Authority = core.AuthorityOperator
	if _, ok := h.TryHandle(context.Background(), "/reject 1a2b3c4d I always take the train", op); !ok {
		t.Fatal("/reject not handled")
	}
	if got != [3]string{"1a2b3c4d", "rejected", "I always take the train"} {
		t.Fatalf("decider got %v", got)
	}
}
