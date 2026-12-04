package core

import "strings"

// THE SYSTEM CHANNELS. The claim resolver mints each of these names itself for a surface that has
// no connector and no person on the other end. They are declared here, in one place, so that code
// which must tell a connector channel from a system surface asks a question instead of carrying a
// second copy of the list. A copy is how the two drift.
//
// WHY THE DISTINCTION MATTERS. A chat connector is a conversation: a person wrote the message and
// the agent can answer them in it. A system channel cannot be asked anything. The operator-chat
// auto-approval depends on that difference. It treats the operator's own message as the approval,
// which is sound only when a person wrote that message in a chat. The control surface resolves to
// Operator authority with no person in a conversation at all, so a turn started there must take
// the normal gate.
const (
	// ChannelControl is the first-party local control surface: CLI, TUI, dashboard websocket.
	ChannelControl = "control"
	// ChannelAPI is the HTTP API. Its authority comes from security.api_authority.
	ChannelAPI = "api"
	// ChannelCron is the scheduler running a job the operator set up.
	ChannelCron = "cron"
	// ChannelListen is the unauthenticated ambient microphone.
	ChannelListen = "listen"
	// ChannelUnknown is a channel turn that carried no claim context.
	ChannelUnknown = "unknown"
)

// THE CHAT CONNECTORS. Each name is a messaging adapter where a person writes to the agent and
// reads the answer in the same conversation.
//
// WHY THIS IS AN ALLOWLIST AND NOT A DENYLIST OF SYSTEM SURFACES.
//
// A denylist cannot enumerate its own input. resolveSecurityClaimUncapped returns
// Channel: claim.Platform on the RBAC fast path, so the name is whatever the caller set. The
// callers already write names no denylist of system channels holds: "websocket"
// (internal/api/ws_control_cron_sessions.go), "tui", "benchmark", "agency", "video" and "camera".
// Every one of those would have read as a chat connector, and the first of them is the dashboard
// control surface, which resolves to Operator authority. That is an auto-approval on a surface
// with nobody in a chat.
//
// The connector set, by contrast, IS enumerable. channelRegistrars in
// internal/daemon/daemon_build_channels.go is a fixed table of compile-time names, and
// channel.Router.Register is called only from those registrar functions. No operator value and no
// plugin can add a platform name. So the list below can be complete, and it fails CLOSED: a name
// this file does not hold takes the normal approval gate.
//
// A NEW CONNECTOR TAKES THE NORMAL GATE UNTIL IT IS LISTED HERE. That is the safe direction. The
// symptom is that an operator is asked to approve a call they expected to run, which they can see
// and report. The opposite failure is silent.
const (
	ChannelTelegram = "telegram"
	ChannelSlack    = "slack"
	ChannelDiscord  = "discord"
	ChannelWhatsApp = "whatsapp"
	ChannelSignal   = "signal"
	ChannelMatrix   = "matrix"
	ChannelEmail    = "email"
)

// chatConnectors holds every channel where the sender is a person in a conversation.
//
// WHAT IS DELIBERATELY ABSENT, and why:
//   - a2a. The sender is another agent, not a person. "The operator asked for this in their own
//     message" cannot be true of a machine-to-machine call.
//   - voice, video, camera, listen. These carry captured media, not a message a person typed in a
//     chat they can be answered in. instructionNotWrittenByOperator already refuses an instruction
//     that carries media, so this only states the same rule at the channel.
//   - web. No inbound path sets this platform on a claim today; the dashboard resolves to control.
//     Listing a name nothing produces would be a guess, and the entry would never be tested.
//   - calendar. The registrar wires CalDAV polling. No message arrives on it.
var chatConnectors = map[string]bool{
	ChannelTelegram: true,
	ChannelSlack:    true,
	ChannelDiscord:  true,
	ChannelWhatsApp: true,
	ChannelSignal:   true,
	ChannelMatrix:   true,
	ChannelEmail:    true,
}

// ChannelIsConnector reports whether this channel is a chat connector, where a person sent the
// message and can be sent a reply in the same conversation.
func ChannelIsConnector(name string) bool {
	return chatConnectors[strings.TrimSpace(strings.ToLower(name))]
}

// AddressPlatformSep separates the platform from the id in a qualified address, as in
// "telegram:8086033392". A bare id is NOT an address: no channel adapter exposes a membership
// test, so nothing can work out which platform owns a bare id.
const AddressPlatformSep = ":"

// QualifiedAddress joins a platform and an id into one address. The platform is lower-cased, so
// two spellings of one channel compare equal.
func QualifiedAddress(platform, id string) string {
	return strings.ToLower(strings.TrimSpace(platform)) + AddressPlatformSep + strings.TrimSpace(id)
}

// SplitQualifiedAddress splits a qualified address. ok is false for a bare id, which the caller
// must not treat as an address.
//
// THE PREFIX MUST BE A KNOWN CONNECTOR. A chat id can hold a colon of its own: a Matrix user id is
// "@jon:matrix.org". Splitting on the first colon alone would read that id as the platform "@jon",
// so the owner's own address would stop matching. The prefix is therefore accepted only when it
// names a chat connector this build knows. Everything else is one bare id, which is the safe
// reading: a bare id grants no notice route.
func SplitQualifiedAddress(addr string) (platform, id string, ok bool) {
	platform, id, ok = strings.Cut(strings.TrimSpace(addr), AddressPlatformSep)
	if !ok {
		return "", "", false
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if !ChannelIsConnector(platform) {
		return "", "", false
	}
	return platform, strings.TrimSpace(id), true
}

// ChannelCanDecideApproval reports whether a person on this channel may decide a pending approval:
// answer it, press its buttons, or have their own instruction count as the approval.
//
// EMAIL IS A CHAT CONNECTOR AND STILL CANNOT DECIDE (Jonathan Machen, CTO, 2026-11-13, KOP-310).
// A From address can be forged, and anyone who can read the mailbox can read a code sent to it,
// so no check on a mail proves the operator chose this call. An email may carry a NOTICE of a
// pending approval and nothing more. An email reply to one is data, and the question is asked
// again on a channel that can decide.
//
// This is the one place that rule lives. The answer handler, the button path, the operator-chat
// auto-approval and the notice text all ask it, so they cannot disagree.
func ChannelCanDecideApproval(name string) bool {
	name = strings.TrimSpace(strings.ToLower(name))
	return ChannelIsConnector(name) && name != ChannelEmail
}
