// chat_admission.go defines the live in-chat admission seam shared by every adapter that gates on a
// scope allowlist.
//
// F18 let an operator onboard a group with /admit, so a chat passes the gate without a config edit
// and a daemon restart. It was wired for Telegram only (KOP-106 (#340)). Discord, Signal and Matrix -- three
// adapters registered in the same function, immediately after -- received only their static
// config-time allowlists, so an operator running any of them had to hand-edit config and restart:
// exactly the workflow F18 was built to eliminate.
//
// Nothing about the backing store was Telegram-specific. RBACRepository.IsChatAdmitted has always
// taken (channel, chatID) and been channel-parameterized. What was missing was the setter on the
// other three adapters and four near-identical lines of wiring.
//
// The reason it was easy to miss on three of four branches is that the registration blocks share no
// helper despite near-identical shapes -- a per-adapter capability has to be added four times, and
// nothing notices when it is added once. So the seam is an INTERFACE, and the daemon wires it by
// iterating adapters rather than by naming them, with a parity gate that fails when a scope-gated
// adapter cannot be admitted into.
package channel

import "strconv"

// ChatAdmitter is implemented by adapters whose scope gate can be extended at runtime.
//
// The scope id is a STRING for every channel, including Telegram's numeric chat id: the RBAC
// admitted-chats table stores it as text, and having each adapter convert its own native form keeps
// one shape here rather than one signature per channel.
type ChatAdmitter interface {
	// SetChatAdmissionChecker installs the live gate. A nil checker means config-only gating, which
	// is the state outside the daemon (tests, pure config evaluation).
	//
	// The channel NAME is not a parameter here: the daemon wires from router.Adapters(), whose key
	// is already the platform name, and passes it into the closure. That is what lets the wiring be
	// a loop rather than one hand-written block per channel.
	SetChatAdmissionChecker(check func(scopeID string) bool)
	// IsScopeAllowed reports whether a scope id currently passes this adapter's gate: the config
	// allowlist, plus anything /admit has admitted.
	//
	// It is exported because the decision is already this adapter's contract to the rest of the
	// system -- Recv silently drops what it denies -- and an unobservable decision is how the
	// Telegram-only gap survived. It is also what the /admit flow needs to tell an operator whether
	// a chat is already allowed before recording a new admission.
	IsScopeAllowed(scopeID string) bool
}

// admitted is the shared helper each adapter's allow-predicate calls. It exists so the ORDER is the
// same everywhere: an explicit allowlist entry wins, then live admission, then the deny-on-empty
// posture. A checker consulted after the empty-allowlist decision would never run on Matrix, which
// fails closed on empty -- the same rule applied in a different order is a different rule.
func admitted(check func(string) bool, scopeID string) bool {
	return check != nil && check(scopeID)
}

// The gate decisions, named uniformly across adapters. Each delegates to that adapter's own
// predicate so there is exactly one implementation of each channel's rule; these exist so the
// decision can be asked for from outside the package, which is what makes a parity gap testable.

func (t *TelegramAdapter) IsScopeAllowed(scopeID string) bool {
	id, err := strconv.ParseInt(scopeID, 10, 64)
	if err != nil {
		return false // a non-numeric id is not a Telegram chat
	}
	return t.isChatAllowed(id)
}

func (d *DiscordAdapter) IsScopeAllowed(scopeID string) bool { return d.isGuildAllowed(scopeID) }

func (s *SignalAdapter) IsScopeAllowed(scopeID string) bool { return s.isSenderAllowed(scopeID) }

func (m *MatrixAdapter) IsScopeAllowed(scopeID string) bool { return m.isRoomAllowed(scopeID) }

// IsScopeAllowed for Slack takes a conversation id. A listed user id is a sender rule, not a
// scope, so it is not consulted here.
func (s *SlackAdapter) IsScopeAllowed(scopeID string) bool { return s.isAllowed(scopeID, "") }

// Compile-time proof that every scope-gated adapter satisfies the seam. A new adapter with an
// allowlist that forgets these methods fails to build the moment it is added here -- and the daemon
// parity gate fails if it is never added at all.
var (
	_ ChatAdmitter = (*TelegramAdapter)(nil)
	_ ChatAdmitter = (*DiscordAdapter)(nil)
	_ ChatAdmitter = (*SignalAdapter)(nil)
	_ ChatAdmitter = (*MatrixAdapter)(nil)
	_ ChatAdmitter = (*SlackAdapter)(nil)
)
