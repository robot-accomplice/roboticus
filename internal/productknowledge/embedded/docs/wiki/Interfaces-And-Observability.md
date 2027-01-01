# Interfaces And Observability

Roboticus has several first-party surfaces: CLI, TUI, Web UI, daemon/service
mode, Telegram, mail, voice, and browser-mediated channels. These surfaces
should share runtime execution paths instead of owning parallel business logic.

## Interface Boundary

First-party UI surfaces should use direct internal seams or runtime
websocket/control channels as appropriate. They should not call Roboticus
same-origin REST APIs for internal product control.

Roboticus REST APIs are external integration surfaces. They are not the normal
implementation path for the Web UI, TUI, or CLI.

Connectors transport input and output. They do not own model routing, memory
policy, agency/autonomy policy, scheduler logic, media interpretation, or
product-knowledge shortcuts.

## Web UI

The Web UI should show every visible page with either working runtime-backed
controls or clear disabled-state language. A blank page, a silent button, or a
generic "API loopback disabled" banner is not enough for release readiness.

Major pages include sessions, memory, skills/plugins, agents, tasks, scheduler,
integrations, observability, prompt performance, wallet, and settings.

The Tasks board (under Agents) surfaces the agent's work in three views (kanban,
list, and timeline): the durable cron, revenue, and agency tasks, plus
work-output tasks the agent records after a turn that produced a real work
product such as an artifact write, a state change, or an outbound action.
Filters cover task source and completed-age.

## TUI

The TUI runs in the same process family as the CLI and can use direct runtime
internals. It should not route itself through an external integration API just
to reach the pipeline. Its job is to provide a terminal interface over the same
central session/message lifecycle.

The TUI should render streaming state, final messages, terminal failures,
reconnect or unavailable state, and clear operator-visible errors.

## Observability

Observability should make failures actionable. Useful traces and logs include:

- model route and provider
- model latency, Roboticus/framework latency, and total latency
- retries and abandoned attempts
- tool selection and tool-call evidence
- guard failures
- scheduler pickup and delivery status
- host resource contention for local models
- media backend, device, consent, and retention decisions

Provider "healthy" should mean configured and reachable enough for the stated
health signal. A provider that is unconfigured, inaccessible, token-exhausted,
or blocked by auth should not be labeled healthy.

## Per-Turn Traces

Roboticus records bounded per-turn diagnostic captures. Every pipeline stage carries
a typed `trace.Stage` enum and decimal `stage_id` recorded in stage watchdog and
span diagnostics so stage transitions are unambiguous in logs and traces. To read
the assembled prompt a turn actually saw:

```bash
roboticus traces prompt <turn_id>
roboticus traces prompt --session <id> --limit 5
```

`traces prompt` renders the captured assembled prompt for a turn (each message's
role and content, with a marker when a message was truncated or the turn was
clipped). Pass a turn ID, or use `--session` to walk the most-recent turns of a
session (`--limit` bounds how many). The role distinguishes raw history (prior
user/assistant turns) from injected recall (system/context messages), which is
what makes a history-bleed diagnosable from recorded state rather than guesswork.

## Self-Audit Telemetry (`get_friction_report`)

The agent has a read-only `get_friction_report` introspection tool that computes
a deterministic operational summary over a lookback window directly from the
SQLite route and tool records. It reports:

- window-relative `context_pressure` saturation (`high` and `critical` turns)
- P95 turn latency
- tool chatter ratio (tool calls per turn)
- per-tool error and suppression counts
- guard retries and abandoned attempts

Operators and the agent can use this report to identify real runtime bottlenecks
from recorded state instead of guessing.

## Channel Progress Narration And Replies

During long turns on supported channels (such as Telegram), Roboticus emits
edit-in-place progress narration so the user sees active work without reply
spam. Telegram connectors preserve quoted reply-to-message context so the agent
sees both the referenced message and the new reply, and escape backslashes in
MarkdownV2 plain text and inline code so Windows paths and code snippets render
intact.

## Multi-Instance A2A Peer Teaming

Roboticus instances can pair over private HTTPS/Tailscale using `[[a2a.peers]]` in
`roboticus.toml` (hot-reloadable: `name`, `url`, `token`, `capabilities`,
`authority_ceiling`, `timeout_seconds`):

- **Authenticated A2A v1 routes (`/api/a2a/v1/*`):** constant-time bearer token
  auth (`A2APeerAuth`) protecting `/status`, `/delegate`, `/delegate/{id}`,
  `/memory/query`, `/memory/share`, and `/artifacts`.
- **Authority & trust boundaries:** each peer's incoming turns are capped at
  `authority_ceiling` (`peer` default; opt-in `operator` for operator-owned
  hosts so paired agents can self-organize and communicate freely). Every
  inbound and outbound exchange writes a transparent, auditable row to
  `peer_interaction_receipts` (recording `direction`, `request_payload`, and
  `response_payload`, inspectable via `GET /api/a2a/receipts`) and emits an
  `a2a_interaction` WebSocket event.
- **Agent teaming tools:** when peers are configured, Roboticus registers
  `list_peers`, `delegate_to_peer`, `query_peer_memory`, `share_with_peer`, and
  `transfer_peer_artifact` (workspace-confined to `peer-artifacts/<peer>/`).

## Wallet And Safety

Wallet and finance-adjacent controls must be explicit about what Roboticus can
observe, what it can propose, and what it can execute. Dangerous or
not-recommended actions require confirmation and audit evidence. User-chosen
footguns are allowed only after clear warning and explicit confirmation.
