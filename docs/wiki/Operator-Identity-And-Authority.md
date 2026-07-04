# Operator Identity And Authority

Roboticus treats messages differently depending on who sent them. Authority is a
finite trust level resolved for every message, not a vague sense of who is
trusted. The operator is the owner of the agent: the identity allowed to drive
operator-level tool use.

## The Authority Ladder

Authority has four levels, ordered from least to most trusted:

| Level | Meaning |
|-------|---------|
| `external` | An unauthenticated or untrusted source. The default when no layer grants authority. |
| `peer` | An allow-listed channel sender or an agent-to-agent (A2A) session peer. |
| `self_generated` | Work the agent originates for itself. |
| `operator` | The top human authority: the owner of the agent. |

Authority is composed across authentication layers: positive grants OR together
(any layer can raise the level), and negative ceilings AND together (the
strictest restriction wins). A caution-level threat scan can bind a downgrade
ceiling regardless of the grant.

The level governs what the message is allowed to drive. MCP or tool availability
is not the same as permission to act: tool selection policy, channel capability
limits, confirmation rules, and audit recording still apply on top of authority.

## Claiming Your Channel

Roboticus recognizes its operator by configured sender/chat IDs
(`security.operator_sender_ids`). When a message's sender or chat ID matches,
the agent grants operator authority to that channel, so your own channel is
treated as the owner without hand-wiring `trusted_sender_ids`. This is the fix
that lets a recognized operator channel (for example your Telegram chat, which
would otherwise resolve to peer) drive operator-level tool use.

Claim your channel from the host:

```bash
roboticus operator claim          # auto-detect your channel identities
roboticus operator claim --id <sender-or-chat-id>   # claim a specific id
```

`claim` detects your channel identities from session history and records them in
`security.operator_sender_ids`. Run it on the host, because host access is the
trust anchor: only someone with access to the machine can declare who the
operator is. Pass `--id` to claim a specific sender/chat ID explicitly instead of
relying on auto-detection.

A non-operator allow-listed peer is unaffected by this and stays at peer. A2A
peers receive peer authority and never operator.

## Onboarding Others In-Chat

Once you are the operator, you can confer a role on another sender from within a
channel, without editing config on the host:

```
/grant <role> <sender_id>      # role: operator, peer, or external
```

For example `/grant peer 12345` binds sender `12345` to the peer role. Onboarding
is operator-initiated by design: the command is HARD-gated on operator authority,
a sender can never self-claim a role, and an operator cannot grant a role to
themselves. The `/grant` verb is parsed in the connector and never routed to the
model, so it cannot be reinterpreted as a normal turn; the daemon then resolves
your actual configured authority (a config/TOML operator is recognized, not
silently refused), authorizes the request, and writes the RBAC binding atomically.
A malformed command or an unknown role gets an explicit refusal reply, never a
silent drop. The RBAC binding is authoritative: removing the sender from
`operator_sender_ids` later does not revoke a role conferred this way.

## Operator Was Formerly Creator

The top human authority level was previously named `Creator`. It was renamed to
`Operator` because the person who creates an agent is not necessarily the one who
operates it. The old name is kept as a backward-compatible alias: a config that
still uses `Creator` (for example `trusted_authority = "Creator"`) loads and
validates, parsing to the same `Operator` level. Prefer `Operator` in new config.

## Troubleshooting

- If your channel is being treated as a peer and cannot drive operator-level
  actions, run `roboticus operator claim` on the host so your sender/chat ID is
  recorded in `security.operator_sender_ids`.
- If a message you expected to be trusted was downgraded, check whether a
  caution-level threat scan applied a ceiling; the strictest restriction wins.
- Authority alone does not authorize an action. Confirmation rules and policy
  still apply to sensitive, destructive, or financial actions.
