package channel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// fakeGranter records the RBAC writes a grant would perform so the authority gate
// can be asserted on what reached (or never reached) the repo. It deliberately
// implements only the rbacGranter subset the onboarding path uses.
type fakeGranter struct {
	createdUsers []string
	bound        []string // "user|channel|sender"
	roles        []string // "user|role"
	failCreate   error
}

func (f *fakeGranter) CreateUser(_ context.Context, name, _ string) (string, error) {
	if f.failCreate != nil {
		return "", f.failCreate
	}
	id := "user-" + name
	f.createdUsers = append(f.createdUsers, id)
	return id, nil
}

func (f *fakeGranter) BindSender(_ context.Context, userID, channel, senderID, _ string) (string, error) {
	f.bound = append(f.bound, userID+"|"+channel+"|"+senderID)
	return "bind-" + senderID, nil
}

func (f *fakeGranter) SetRole(_ context.Context, userID, role, _ string) error {
	f.roles = append(f.roles, userID+"|"+role)
	return nil
}

func (f *fakeGranter) wroteAnything() bool {
	return len(f.createdUsers) > 0 || len(f.bound) > 0 || len(f.roles) > 0
}

// TestGrantOnboarding_OperatorCanGrant: onboarding is operator-INITIATED. An
// existing operator (resolved authority == AuthorityOperator) issuing
// `/grant peer <sender>` must create the binding at the requested role. This is
// WHY the command exists: a role is conferred by an operator, never claimed.
func TestGrantOnboarding_OperatorCanGrant(t *testing.T) {
	g := &fakeGranter{}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "/grant peer 99887766",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityOperator,
		InvokerSenderID:  "1000",
	})
	if err != nil {
		t.Fatalf("operator grant returned error: %v", err)
	}
	if !res.Handled {
		t.Fatal("a /grant command from an operator must be handled")
	}
	if res.Refused {
		t.Fatalf("operator grant must not be refused: %q", res.Reply)
	}
	if len(g.bound) != 1 || !strings.HasSuffix(g.bound[0], "|telegram|99887766") {
		t.Fatalf("expected a telegram binding for the target sender, got %v", g.bound)
	}
	if len(g.roles) != 1 || !strings.HasSuffix(g.roles[0], "|peer") {
		t.Fatalf("expected the target to be assigned role=peer, got %v", g.roles)
	}
}

// TestGrantOnboarding_NonOperatorRefused: the HARD authority gate. A sender whose
// resolved authority is below operator (here Peer) must be REFUSED explicitly and
// must create NO binding. This is the anti-self-claim invariant: authority is
// operator-granted, so a non-operator can never confer a role on anyone.
func TestGrantOnboarding_NonOperatorRefused(t *testing.T) {
	for _, lvl := range []core.AuthorityLevel{core.AuthorityExternal, core.AuthorityPeer, core.AuthoritySelfGenerated} {
		g := &fakeGranter{}
		res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
			Text:             "/grant operator 2000",
			Channel:          "telegram",
			InvokerAuthority: lvl,
			InvokerSenderID:  "2000",
		})
		if err != nil {
			t.Fatalf("authority %v: refusal must not surface as error: %v", lvl, err)
		}
		if !res.Handled {
			t.Fatalf("authority %v: a /grant command must be recognized (handled) so it can be refused", lvl)
		}
		if !res.Refused {
			t.Fatalf("authority %v: a non-operator /grant MUST be refused, never honored", lvl)
		}
		if g.wroteAnything() {
			t.Fatalf("authority %v: a refused grant must write NOTHING, got users=%v bound=%v roles=%v",
				lvl, g.createdUsers, g.bound, g.roles)
		}
		if res.Reply == "" {
			t.Fatalf("authority %v: a refusal must be explicit (non-empty reply), never silent", lvl)
		}
	}
}

// TestGrantOnboarding_NoSelfClaimPath: there is NO path by which an unknown sender
// promotes itself. An unknown invoker resolves to AuthorityExternal (the floor),
// and even when the target sender IS the invoker, the operator gate refuses it.
func TestGrantOnboarding_NoSelfClaimPath(t *testing.T) {
	g := &fakeGranter{}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "/grant operator 5555",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityExternal, // unknown/unbound sender floors here
		InvokerSenderID:  "5555",                 // target == invoker (self-claim attempt)
	})
	if err != nil {
		t.Fatalf("self-claim attempt must not error: %v", err)
	}
	if !res.Refused || g.wroteAnything() {
		t.Fatalf("an unknown sender must NOT be able to promote itself; refused=%v wrote=%v",
			res.Refused, g.wroteAnything())
	}
}

// TestGrantOnboarding_UnknownRoleRejected: the requested role must be a member of
// the RBAC role set. An operator naming a bogus role gets a rejection and no write,
// so a stored role string can never be an arbitrary, unmapped value.
func TestGrantOnboarding_UnknownRoleRejected(t *testing.T) {
	g := &fakeGranter{}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "/grant superadmin 4242",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityOperator,
		InvokerSenderID:  "1000",
	})
	if err != nil {
		t.Fatalf("unknown role must be a clean rejection, not an error: %v", err)
	}
	if !res.Handled || res.Refused == false {
		t.Fatalf("an unknown role must be rejected: handled=%v refused=%v", res.Handled, res.Refused)
	}
	if g.wroteAnything() {
		t.Fatalf("a rejected role must write nothing, got %v / %v", g.bound, g.roles)
	}
	if !strings.Contains(strings.ToLower(res.Reply), "role") {
		t.Fatalf("rejection should name the role problem, got %q", res.Reply)
	}
}

// TestGrantOnboarding_NotACommand: ordinary chat text is left alone (not handled),
// so the onboarding gate never intercepts normal messages.
func TestGrantOnboarding_NotACommand(t *testing.T) {
	g := &fakeGranter{}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "hello there, what's the weather",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityOperator,
		InvokerSenderID:  "1000",
	})
	if err != nil {
		t.Fatalf("non-command must not error: %v", err)
	}
	if res.Handled {
		t.Fatal("ordinary chat must not be treated as a /grant command")
	}
	if g.wroteAnything() {
		t.Fatal("ordinary chat must trigger no RBAC write")
	}
}

// TestGrantOnboarding_Malformed: a /grant with missing arguments is handled (so the
// user gets feedback) and refused, with no write.
func TestGrantOnboarding_Malformed(t *testing.T) {
	g := &fakeGranter{}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "/grant peer",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityOperator,
		InvokerSenderID:  "1000",
	})
	if err != nil {
		t.Fatalf("malformed command must not error: %v", err)
	}
	if !res.Handled || !res.Refused || g.wroteAnything() {
		t.Fatalf("malformed /grant must be handled+refused with no write: %+v wrote=%v", res, g.wroteAnything())
	}
}

// TestGrantOnboarding_CreateFailureSurfaces: a repo error during the write is
// surfaced (fail-loud), not swallowed into a fake success.
func TestGrantOnboarding_CreateFailureSurfaces(t *testing.T) {
	g := &fakeGranter{failCreate: errors.New("db down")}
	res, err := handleOnboardingCommand(context.Background(), g, onboardingRequest{
		Text:             "/grant peer 7777",
		Channel:          "telegram",
		InvokerAuthority: core.AuthorityOperator,
		InvokerSenderID:  "1000",
	})
	if err == nil {
		t.Fatal("a repo write failure must be surfaced as an error, never hidden")
	}
	if res.Refused {
		t.Fatal("an infrastructure failure is not an authority refusal")
	}
}
