# Agency And Autonomy

Agency and autonomy are related, but they are not the same setting.

- Agency controls how proactively Roboticus searches for useful work.
- Autonomy controls when Roboticus must ask before executing approved work.

Roboticus does not use these controls as vague prompt tone. They are finite
runtime settings with named stops, policy checks, and audit records.

## Agency Levels

| Level | Meaning |
|-------|---------|
| `disabled` | Roboticus does not initiate work discovery. |
| `conservative` | Roboticus only inspects explicit follow-ups and scheduled checks. |
| `balanced` | Roboticus also reviews active tasks, recent sessions, and obvious workspace signals. |
| `proactive` | Roboticus looks for stale work, failed jobs, blocked threads, and maintenance opportunities. |
| `aggressive` | Roboticus searches broadly within allowed scopes, while still obeying policy and resource limits. |

## Autonomy Levels

| Level | Meaning |
|-------|---------|
| `always_ask` | Every action is proposed first and waits for confirmation. |
| `ask_for_writes` | Read-only diagnostics can run; writes and external effects require confirmation. |
| `ask_for_sensitive_actions` | Reversible low-risk work can run; sensitive or broad-impact actions require confirmation. |
| `ask_only_on_policy_escalation` | Approved non-destructive work can run; policy escalation asks first. |
| `never_ask_not_recommended` | Roboticus can execute approved work without confirmation where policy allows. This is intentionally warned because it is easy to over-authorize. |

## Safety Model

Roboticus is not designed to override the operator forever. If you deliberately
choose a risky configuration after warnings and confirmation, that choice is
allowed and audited.

Dangerous, destructive, privacy-sensitive, credential-sensitive, financial,
legal, or explicitly not-recommended changes require an additional confirmation
step. Confirmation protects against accidental footguns; it is not a denial of
operator authority.

Operator authority is the top human trust level (formerly named Creator). It is
the level allowed to drive operator-level work, distinct from a peer or external
source. Roboticus recognizes its operator by the configured operator identity, so
claiming your own channel (`roboticus operator claim`) grants that channel
operator authority for confirmations and approved execution. See
[Operator Identity And Authority](Operator-Identity-And-Authority.md).

## Autonomous Payments

Roboticus can settle pay-per-use endpoints on its own when a task requires one
(the HTTP 402 / x402 flow). It is optional and off by default: it stays dormant
until you configure a wallet, an RPC endpoint, and a passphrase, so a default
install never spends.

When enabled, every payment is gated fail-closed by the `[treasury]` policy: a
per-payment cap, spend budgets tracked from a ledger, and a minimum reserve. If
any limit would be exceeded, the payment is rejected before it is signed. The
wallet is self-custody, signing from a key only you control
(`roboticus wallet import`); Roboticus never takes custody of funds. See
`[treasury]` in the configuration reference for the limit fields.

## What Happens When Roboticus Finds Work

1. A runtime-owned provider observes durable state such as scheduler state,
   tasks, memory, or workspace signals.
2. The central agency service creates a candidate action with evidence.
3. Runtime policy classifies the candidate as blocked, observe-only, propose
   only, requires confirmation, or execute allowed.
4. Approved execution goes through the normal pipeline, tools, guards,
   telemetry, and finalization path.
5. The result and policy decision are recorded for later inspection.

Scheduler jobs, dashboard controls, and connectors can trigger or display
agency behavior. They do not decide what is allowed or execute business logic
themselves.

## Proactive Idea Proposals And Dedup

When `[agency.outreach]` is enabled (`enabled = true`), Roboticus admits the
`propose_idea` action class in `propose_only` mode so Dreaming Phase 3
reflection ideas can reach configured outreach channels without requiring
manual inclusion in `agency.allowed_action_classes`.

To prevent stale or duplicate outreach, `[memory.inspiration]` provides
configurable filters in `roboticus.toml`:

- `open_loop_max_age_days` (default `3`): drops older `working_memory` open loops.
- `evidence_max_age_days` (default `7`; `< 0` disables): drops older episodic and semantic evidence.
- `dedup_lookback_hours` (default `72`; `< 0` disables): suppresses ideas that cite only evidence already pitched in recent `inspiration_ideas` (any status).
- `dedup_similarity_threshold` (default `0.45`; `< 0` disables): suppresses rephrased duplicate titles/next steps by Jaccard token overlap.

Per-turn loop guards are also configurable under `[agent]` (`max_read_only_exploration`
and `read_only_hard_cap`, hot-reloadable) so local models do not spend long turns
in read-only exploration loops.

## Troubleshooting

- If Roboticus does nothing, check whether agency is disabled or the allowed
  scopes/action classes are too narrow.
- If Roboticus keeps asking, check the autonomy level and candidate risk
  classification.
- If Roboticus claims it acted, there should be audit evidence. Missing audit
  evidence is a bug.
- If a long action fails, Roboticus should send a visible failure explanation
  rather than leaving the channel silent.
