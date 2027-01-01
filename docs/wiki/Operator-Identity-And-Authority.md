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

Direct pipeline stages and the LLM tool loop share one unified
`SecurityEvaluator` (`EvaluateAuthority`, `EvaluateDirectStage`,
`CheckProtectedPath`, and `ReadOnlyToolSurface`). A direct stage cannot bypass
authority checks, protected-path restrictions, or read-only tool surfaces that
bind the tool loop.

`FIRMWARE.toml` is read-only to the agent (`read_file` allowed; `write_file`,
`edit_file`, `bash`, and direct writes denied) so core safety rules remain
operator-only. `OS.toml` remains agent-writable so the agent can update its own
personality and operating preferences when instructed.

## Claiming Your Channel

Roboticus recognizes its operator by configured sender/chat IDs
(`security.operator_sender_ids`). When a message's sender or chat ID matches,
the agent grants operator authority to that channel, so your own channel is
treated as the owner without hand-wiring `trusted_sender_ids`. This is the fix
that lets a recognized operator channel (for example your Telegram chat, which
would otherwise resolve to peer) drive operator-level tool use.

**Email is the exception, and it is deliberate.** An email's `From:` header is
text chosen by whoever sent the message. Unless Roboticus authenticates the sender,
inbound email is capped below operator authority no matter what
`operator_sender_ids` says. Otherwise anyone who knows your address could type it
into a `From:` header and act as you.

Sender authentication is off by default. To turn it on, set BOTH of these:

1. Set `channels.email.authserv_id` to the authserv-id of your own mail provider.
   Read the value from the `Authentication-Results` header of mail you receive.
   Roboticus trusts only the topmost header that carries this id, because a sender can
   write any header below it.
2. Set `dkim.enabled` to `true`. Roboticus then verifies the message signature itself.

Either setting alone authenticates nobody. A sender passes only when both checks
pass, the provider reports an aligned DMARC pass, and the sender matches an
identity you bound (`operator_sender_ids`, `trusted_sender_ids`, or the channel
allow list). Mail that does not pass stays at peer authority.

Run `roboticus security audit` to see the state of this control. A half-configured
control is reported as a warning, not as OK.

Restrict who may mail the agent at all with `channels.email.allowed_senders`.
This applies whether or not sender authentication is on.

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
/grant <role|preset> <@username|sender_id>    # order-independent
```

For example `/grant peer 12345` binds sender `12345` to the peer role. The two
arguments may be given in EITHER order (`/grant assistant @alice` or
`/grant @alice assistant`): the grant is whichever argument is a recognized
role or preset, the other is the target. An `@handle` is resolved
case-insensitively from senders the agent has already seen (Telegram's API
can't resolve an arbitrary `@username`), so you can onboard by the handle
visible in a group chat; an `@handle` the agent has never seen, or an ambiguous
target, is refused explicitly rather than guessed.

Onboarding is operator-initiated by design: the command is HARD-gated on
operator authority, a sender can never self-claim a role, and an operator cannot
grant a role to themselves. The `/grant` verb is parsed in the connector and
never routed to the model, so it cannot be reinterpreted as a normal turn; the
daemon then resolves your actual configured authority (a config/TOML operator is
recognized, not silently refused), authorizes the request, and writes the RBAC
binding atomically. A malformed command or an unknown role gets an explicit
refusal reply, never a silent drop. The RBAC binding is authoritative: removing
the sender from `operator_sender_ids` later does not revoke a role conferred this
way.

### Role Presets

A preset is a turnkey role: a code-defined authority level plus a starting tool
policy, so you can confer a ready-made role instead of hand-listing tools.
`/grant <preset> <target>` (or, from the host, `roboticus user grant-preset
<channel> <sender_id> <preset>`) binds the identity, assigns the preset as its
role, and installs the preset's starting tool policy - without clobbering a
policy you have already customized.

| Preset | Role | Starting tool policy |
|--------|------|----------------------|
| `assistant` | peer | deny `bash` |
| `read-only` | external | allow only `recall_memory`, `web_search`, `http_fetch`, `get_tool_list`, `read_inbox` |
| `restricted` | peer | deny `bash`, `write_file`, `edit_file` |

A preset's authority is defined in code, never in config or the database, so a
stored preset role can never silently escalate past the trust level the pipeline
gates on.

### Per-Role Tool Policy

You can restrict which tools the agent may call on behalf of a bound user of a
given role. This layers ON TOP of authority gating and is PURELY RESTRICTIVE - a
policy can only forbid tools, never grant one the role's authority would deny.

```bash
roboticus user role-policy <role> --deny <t1,t2>   # forbid these, allow the rest
roboticus user role-policy <role> --allow <t1,t2>  # allow ONLY these
roboticus user role-policy <role> --clear          # authority gating only
```

`--deny` and `--allow` are mutually exclusive, and an empty allow-list denies
all tools. Roles are `operator`, `peer`, and `external`. With no flags the
command prints the current policy. Every change is audited.

## Admitting a Group In-Chat

To let the agent operate in a group chat, run `/admit` inside that chat. It takes
no arguments - it onboards the chat the message was sent in, replacing
hand-edited `allowed_chat_ids`. Like `/grant` it is operator-initiated: the
connector only recognizes the verb, and the daemon authority-gates it on operator
authority (a non-operator's `/admit` is refused and audit-logged, never silently
dropped). It is idempotent - re-admitting a chat keeps the original admitter - and
the admission is audited.

Manage admissions from the host:

```bash
roboticus user admitted-chats <channel>            # list admitted chats (admitter + when)
roboticus user revoke-chat <channel> <chat_id>     # revoke an admission (undo /admit)
```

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
