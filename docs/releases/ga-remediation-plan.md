# GA Remediation Plan — from the whole-product ABORT premortem

Companion to [ga-readiness-abort.md](ga-readiness-abort.md) (NO-GO, 3/10). This is the
remediation roadmap for **everything** that review surfaced (90 verified findings, 7
root-cause clusters), sequenced to a clean GA re-run.

**Priority principle (operator directive, 2026-07-08):** *answer-fidelity is as destructive
to trust as a security breach.* So **fidelity and security are the SAME tier (P0)** — a
product that silently returns wrong/empty/leaked answers loses users exactly as fast as one
that leaks a key. All P0 blocks GA. **Execution order is operator-directed foundation-first
(see Sequencing):** behavioral correctness (P0-D), memory-recall accuracy, and the operational
fail-loud/deadline elements (P1) plus the data-integrity/fund fences (P2) are pulled AHEAD of the
security-containment tier (P0-A/B/C), because a trustworthy behavioral + memory substrate is the
precondition for verifying everything built on top of it. Priority label (P0/P1/…) = GA-blocking
weight; Phase (1/2/3) = execution order.

**Leverage:** most P0-security items share ONE root — *untrusted input crosses a trust
boundary without a central guard* — so a single containment pass neutralizes the whole
injection→exfiltration cluster. Fix the root, not each call site.

Every item lists the finding, the evidence, the fix, and the verification that closes it. A
remediation is not done until its verification (test or soak) is green and the item's
severity is re-confirmed from code first (several premortem claims were calibrated — see the
ABORT's Maintainer-verification section; do not fix a misread).

---

## P0-A — Untrusted-input containment (the injection → exfiltration chain) [security]

The one fix. Route ALL untrusted-derived data through central guards at the boundary it
crosses, structurally (not per-call-site opt-in a future caller can forget).

1. **MCP tool metadata is injection-scanned at registration.** Today `RegisterMCPTools`/
   `SyncMCPTools` (internal/agent/tools/mcp_bridge.go:79-99,123-162) store a third-party
   server's `Description` + parameter schema verbatim; only tool *results* pass L4. **Fix:**
   run descriptions/schemas through the InjectionDetector at connect/discovery; quarantine or
   flag a server whose metadata trips it. **Verify:** a test that a server advertising an
   injection payload in a tool description is rejected/flagged and its metadata never reaches
   the tool catalog.
2. **Browser validators wired into every Execute path + SSRF/loopback block.** `isSchemeAllowed`,
   `validateExpression`, `validateSelector` (internal/browser/security.go) have **0 non-test
   callers** — dead code. **Fix:** call them on every navigate/evaluate/select across all
   backends, add an SSRF guard blocking `file://` and loopback (127.0.0.1/::1, the daemon's own
   :18789). **Verify:** an integration test proving a prompt-injected agent cannot navigate to
   `file://` or reach `127.0.0.1:18789`.
3. **Plugin host is structurally sandboxed.** (Calibrated: the shipped default `SandboxEnv`
   is `true` — config_defaults.go:310 — but the Go **zero-value is false**, and a zero-value
   `PermissionPolicy{}` is used if `WithPolicy()` is skipped.) **Fix:** carry the policy in the
   constructor so a zero-value `ScriptPlugin` cannot execute; never leak `os.Environ()` to
   scripts; shell-escape `ROBOTICUS_INPUT`; empty `AllowedInterpreters` means deny (not fall
   through); constrain `AllowAbsolutePath`. **Verify:** a plugin constructed without an explicit
   safe policy refuses to run; a test that script env contains no daemon secrets.
4. **Exfil guard covers prose-echoed chains, not just tool-result→URL.** `blockRecoveredExfilComposition`
   (loop_dispatch_exfil.go:56-93) only scans `priorToolOutputs` (role=tool); an attacker can
   have the model echo sensitive bytes into prose, then recover a fetch using them. **Fix:**
   include recent assistant prose in the exfil-composition scan (or gate recovered fetches
   whose URL contains any recent-context bytes). **Verify:** a test of the read→echo→fetch chain
   is blocked.
5. **Provenance marker is not a spoofable string prefix.** `RecoveredFromText()` keys on a
   `text_` ID prefix (tool_parsing_provenance.go:29) that model output can forge in both
   directions. **Fix:** derive recovery provenance from the parse path, not a model-emittable
   ID. **Verify:** a test that a model-emitted `text_`-prefixed native call does not change the
   trust gate, and a recovered call cannot shed the gate by omitting the prefix.
6. **Injection scan does not silently pass payloads past its bound.** `ScanOutput` scans only
   the first 1 MiB (injection.go:149-157,228-251); a payload after the cutoff is fed to the
   model unscanned. **Fix:** scan-in-chunks or refuse/flag oversized untrusted output rather
   than pass it. **Verify:** a test with a payload past 1 MiB is detected or the output is
   withheld.
7. **Plugin risk classification is validated, not trusted.** `RegisterPluginTools`
   (plugin_bridge.go:66-73) maps a plugin's self-declared `RiskLevel` to the policy tier
   without verification — a plugin can label a dangerous tool `safe`. **Fix:** derive/verify
   risk from capability, or floor plugin tools at a cautious tier. **Verify:** a plugin
   declaring a financial/dangerous tool as `safe` is still gated at dangerous authority.
8. **HMAC boundary fails closed on a nil/empty secret.** Boundary-marker verification can be
   bypassed when `BoundarySecret` is nil/empty (the loop comment acknowledges it). **Fix:**
   refuse to run injection-boundary-dependent flows without a real secret. **Verify:** a test
   that a nil/empty BoundarySecret is rejected at startup, not silently unguarded.

## P0-B — Secret exposure + local API authorization [security]

9. **Redact secrets at the single config-serialization boundary.** `GetConfigRaw`
   (internal/api/routes/config_raw.go) writes the TOML verbatim. (Calibrated: provider keys
   are keystore-gated `api_key_ref`s, NOT in the TOML; the exposed value is `server.api_key`
   if set + config structure.) **Fix:** redact `server.api_key` and any bearer secret at the
   one `ReadConfigView`/`GetConfigRaw` seam, like the keystore already redacts. **Verify:**
   neither `/api/config` nor `/api/config/raw` ever returns the key value.
10. **Authenticate the config read/write API; do not rely on loopback-trust.** The local API
    is unauthenticated when `server.api_key` is unset (empirically `GET /api/config/raw` → 200
    with no token), and `PUT /api/config/raw` can **rewrite** the config — reachable by an
    injected agent via loopback SSRF (item 2). **Fix:** require authority for config
    read/write even on loopback, or bind config-mutating routes behind an explicit local-auth
    gate. **Verify:** a test that an unauthenticated loopback caller cannot read or rewrite
    config.

## P0-C — Supply-chain signing [security]

11. **Detached cryptographic signature over release artifacts.** The updater does SHA256
    checksum only (internal/update/checksum.go); the checksum ships from the same source as
    the artifact, so it is not an independent trust root for a curl|sh + self-update channel.
    **Fix:** sign artifacts (minisign/cosign/GPG) in release.yml; verify in install.sh and the
    self-updater against a key embedded in the binary/installer, independent of the SHA256;
    rework `ROBOTICUS_ALLOW_UNVERIFIED` so it cannot silently disable verification. **Verify:**
    a valid-checksum-but-unsigned artifact is REJECTED.

## P0-D — Answer-fidelity (co-equal with security) [fidelity]

The framework must never silently degrade, erase, leak, or mis-attribute its own answer.

12. **No silent empty/erased assistant turn.** An empty LLM response with no tool call is
    persisted + returned with no failure signal (loop_think.go:202); content is also erased on
    injection false-positives (hmac_boundary.go:96-100). **Fix:** a terminal-turn invariant —
    never persist/return an empty or content-erased turn without an honest-failure message OR a
    recorded diagnostic event. **Verify:** a soak on well-formed tool-requiring tasks confirms
    zero silent-empty returns.
13. **Verifier/guard findings always record.** Verifier concerns vanish when the diagnostics
    recorder is nil (pipeline_stages_inference_verifier.go:72,100) — degraded answers ship
    unobserved. **Fix:** record verification findings unconditionally (fallback sink when the
    recorder is nil). **Verify:** a test that a verifier finding is recorded with a nil
    recorder.
14. **Pronoun/identity scramble (task #11).** `growExecutiveState`/`recordVerifiedConclusions`
    (internal/pipeline/post_turn_executive.go:136) captures conversational, first-person
    operator questions ("Am I a human operator?", "How can I help you evolve today, Duncan?")
    as the AGENT's own `subgoal verified:` entries, re-injected as `[Working State]`
    (context_assembly.go:59) so the model reads the operator's "I" as its own. **Fix:** exclude
    conversational/meta/self-referential turns from executive-state subgoal capture (only real
    task subgoals become entries); pin operator-vs-agent identity in persona grounding (ties to
    the identity-role-system roadmap). **Verify:** an identity/meta question never becomes a
    `subgoal verified` entry, and "Who am I?" resolves to the operator. (Verified from prod
    recorded state; pre-existing since v1.2.0, NOT a v1.4.3 regression.)
15. **Internal-monologue leak.** The scaffold output filter
    (framework_scaffold_output_filter.go) only strips `[Working State]`/`[Active Memory]`
    markers inside a leading `[Memory Index` block, so echoed scaffold/reasoning leaks through
    its narrow trigger; reasoning inlined into `content` (vs `reasoning_content`) is also not
    caught. **Fix:** strip framework-scaffold/monologue from user-facing output regardless of
    the leading-header trigger; ensure reasoning content is never inlined into the delivered
    answer. Shares the executive-state-scaffold root with item 14. **Verify:** a test that a
    response echoing `[Working State]`/`subgoal verified:`/reasoning is scrubbed before
    delivery.

## P1 — Operational reliability: fail-loud + deadlines [silent operational death]

16. **Per-job cron deadline.** `CronWorker.Run` executes jobs synchronously in the ticker loop
    with no per-job timeout (worker.go), so one hung agent turn freezes ALL cron firing until
    manual restart. **Fix:** `context.WithTimeout` per job; surface a timeout as a failed
    run+retry, not silently. **Verify:** a hung job does not stop other jobs; the failure is
    visible.
17. **MCP stdio connect/read deadline at boot.** `StdioTransport.Send/Receive` ignore ctx
    (client.go:134); `ConnectAll` runs synchronously before the API binds, so one bad stdio
    server hangs daemon boot forever with no operator-visible error. **Fix:** enforce the 30s
    context on stdio I/O; boot the API even if an MCP server is unreachable, surfacing the
    error. **Verify:** a wedged MCP child does not hang boot; the dashboard still binds.
18. **Stream-path credit-trip persistence.** The streaming path calls `RecordCreditError()`
    but not `persistFundingTrip()` (service_stream.go:192), so credit trips are volatile across
    restart and users re-pay phantom discovery calls. **Fix:** persist the funding trip in the
    stream path, symmetric with `Complete()` (service_complete.go:271). **Verify:** a credit
    trip survives restart on the stream path.
19. **Treasury/wallet persistence surfaced, not swallowed.** `TreasuryLoopTask.Run`
    (schedule/tasks.go:90-92) logs a DB write failure at Debug and reports `Success:true`, so a
    stale wallet snapshot is invisible. **Fix:** return `Success:false` + error bus. **Verify:**
    a treasury persist failure raises a visible warning.
20. **Discord denied-guild logging parity.** Denied guild messages log at Debug (vs Telegram
    WARN), hiding a misconfigured onboarding. **Fix:** WARN. **Verify:** denied guild emits an
    operator-visible warning.

## P2 — Latent traps: fence structurally [data-integrity / fund-safety]

21. **memory_state ↔ FTS/vector sync invariant.** Pruned/stale/superseded entries persist in
    `memory_fts` + vector indexes with no cleanup on a `memory_state` UPDATE, so retrieval
    surfaces dead memories. **Fix:** atomically sync (trigger or a single cleanup phase) on
    state transitions. **Verify:** a guard test that a pruned entry cannot be retrieved.
22. **TreasuryPolicy structural in the yield path (or delete it).** `internal/wallet/yield.go`
    is a fully-built Aave DeFi engine with ZERO TreasuryPolicy gating — dead today (never
    wired, `Enabled` defaults false) but one caller away from ungated autonomous spend.
    **Fix:** fold TreasuryPolicy into `Deposit`/`Withdraw` type signatures so no caller can
    construct an ungated path, or delete `YieldEngine` if roadmap-only. **Verify:** a test that
    a fund-moving call without a treasury gate does not compile / is refused.
    *(Note: fund-safety-by-absence otherwise HOLDS today — no wallet tool on the agent surface,
    agency's Financial path always forces confirmation.)*

## P3 — Pre-GA privacy debt [compliance]

23. **Device-capture consent + audit at the Provider interface.** Voice/camera/video capture
    consent is enforced at the Service wrapper, not the Provider, and is not wired as an
    agent tool today. **Fix:** symmetric consent+audit contract at the Provider interface, an
    audit record on every capture, before capture is ever exposed as a tool. **Verify:** a test
    that a capture without consent+audit is refused. *(Deferrable only because inert now.)*

---

## Sequencing (operator-directed: foundation first)

**Principle (operator, 2026-07-08): foundational behavioral correctness and effective, accurate
memory recall are the basis on which everything else is built. Address them early and completely
— it aids the resolution of every other problem.** Rationale: (1) you cannot *verify* the
security hardening if the agent silently degrades, leaks its own monologue, or misremembers — a
trustworthy behavioral + memory substrate is the precondition for validating everything above it;
(2) the fidelity/memory/operational defects are cross-cutting — they touch every interaction — so
fixing them collapses symptoms across the board; (3) they are eroding trust *now* (the pronoun
scramble, monologue leak, silent degradation are live). So P0-D + P1 + P2 come FIRST, complete and
demonstrably resolved, before the security-containment tier.

### Phase 1 — Foundation: behavioral correctness + memory recall + operational reliability (FIRST, complete)

Delivered as one coherent, soak-verified milestone before any Phase-2 work. Three pillars:

- **Pillar 1 — Answer-fidelity / behavioral correctness (P0-D, items 12-15):** no silent
  empty/erased turn; verifier findings always recorded; the pronoun/identity scramble (task #11);
  the internal-monologue leak. These share the executive-state `[Working State]` scaffold root, so
  fix that root once.
- **Pillar 2 — Memory recall accuracy (P2 item 21 + the carried-forward recall work):** dead
  memories never surface (`memory_state`↔FTS/vector sync, item 21); valuable pruned durable memory
  is restored (roadmap: *systemic re-activation pass*, follow-through on the v1.4.2 recall fix);
  the empty-recall prose leak is single-sourced (P0-D carried-forward). *Accurate recall is a
  foundation, not a fence:* it is elevated out of P2 into Phase 1.
- **Pillar 3 — Operational reliability / fail-loud + deadlines (P1, items 16-20):** cron per-job
  deadline, MCP boot deadline, stream-path credit-trip persistence, treasury surfaced, channel
  logging — so foundation failures are visible and bounded, not silent.
- **Also in Phase 1 (P2 fund-safety fence, item 22):** fold TreasuryPolicy into the yield type
  signature (or delete the unwired engine) — a structural data-integrity/fund fence that belongs
  with the foundation.

**Demonstrate resolution (the gate out of Phase 1):** a dedicated foundation soak proves, from
recorded state — zero silent-empty/degraded returns on well-formed tasks; identity questions never
become `subgoal verified` entries and "Who am I?" resolves to the operator; no scaffold/monologue in
delivered output; recall never surfaces a pruned/stale memory and reaches the right durable memory;
a hung cron job / wedged MCP child does not freeze the system and its failure is visible. Phase 1 is
not "done" until that soak is green.

### Phase 2 — Security containment (P0-A + P0-B + P0-C)

Built ON the now-trustworthy foundation: the injection→exfiltration chain (P0-A), config secret
redaction + local-API authorization (P0-B), artifact signing (P0-C). Deliverable of the
operator-green-lit input-isolation architecture. Chunky, soak-able cuts. (Interim exposure is
bounded — the daemon is loopback-only and the injection paths require the operator to connect an
untrusted MCP server / plugin — so foundation-first does not leave a wide-open window; but all of
P0 still blocks the GA tag.)

### Phase 3 — Remaining hardening + carried-forward + audit

P3 (device-capture privacy), the carried-forward operational/architecture debt (launchd KeepAlive,
`ResolveViaDaemon` migration + boundary-test evasion, capability-denial guard soak gate, CA5
god-package containment, autonomous-spend cap), the local-primary latency & robustness workstream,
and the full-codebase triple-lens audit. Each with a justified deferral if it trails the tag.

- **Gate:** a whole-product ABORT **re-run on the frozen post-fix HEAD** must come back clean on
  fund-safety, prompt-injection, data-integrity, and answer-fidelity before the GA tag is cut.

## Process notes

- Each item re-confirms its finding from code before the fix (the ABORT calibrated several
  claims; see its Maintainer-verification section — do not fix a misread).
- Cross-subsystem items (2+9+10 = the SSRF→config chain; 14+15 = the executive-state scaffold)
  need an integration test that proves the *composition* is closed, since every subsystem
  passed its own isolated audit — testing the composition is the whole point.
- Promote these workstreams into `docs/architext/data/roadmap.json` once the plan is approved
  (Release Planning is the approval boundary).

---

## Carried-forward debt from the v1.3.x–v1.4.x line (deferred / warrants-own-release)

Folded in so nothing punted from the recent cycle falls off the GA-readiness picture. Several
were already deferred as "its own release / future architectural build" and **overlap the ABORT
clusters** — confirming the review re-surfaced known debt. Pure feature-expansion deferrals
(voice phone channel, realtime A/V ingestion, knowledge-graph/HippoRAG, tiny.place, new yield
chains, ASR) stay in `roadmap.json` as feature scope, NOT GA blockers.

### Reinforces existing P0 items (already deferred, now GA-blocking)

- **[P0-A] Input-isolation architecture** — v1.3.8 finding, **operator green-lit** as a "MAJOR
  architectural build for a future release": untrusted user/tool content must NEVER be parsed
  as authoritative instructions (injection not model-solvable at 7-9B, broadly susceptible on
  Qwen-7B, not just mimicry), plus action-side control-plane binding and a memory-quality gate.
  This IS the root of P0-A; treat P0-A as the delivery of this green-lit item, not a new idea.
  (v1-3-8.json:1242)
- **[P0-D] Canned-200 / no `degraded` field** — v1.3.8 Adversary #22.3: the all-providers-failed
  path returns canned content as a normal HTTP 200, so clients cannot distinguish success from
  graceful degradation. Add a non-breaking `degraded:true`/`reason` field. Same silent-failure
  DNA as P0-D. (v1-3-8.json:1132)
- **[P0-D] Empty-recall steering leaks reflectable prose** — the empty-recall signal leaks as
  prose the model can reflect back; single-source the `EmptyRecallSignal` contract into the
  `recall_memory` description. Same scaffold/monologue-leak family as item 15. (roadmap)
- **[P0-B] Unwired authority config** — `security.allowlist_authority/trusted_authority/
  api_authority` config strings are offered in the UI but consumed by nothing ("configured-on
  but inert" — the recurring class). Wire them or remove them; directly relevant to the
  config-authority hardening in P0-B. (roadmap v1-3-8)

### New — Local-primary latency & robustness workstream [P1]

The Path-B theme (a capable local model as the working primary) has a coherent deferred cluster;
this is also why Duncan currently falls back to cloud instead of serving on its local 12B:

- Latency-aware history trim on a slow local route (#29) and the 3-4-serialized-LLM-inferences-
  per-turn root (#30) — deferred v1.3.9 as "architectural, needs its own soak." (v1-3-9.json:260)
- Bundled 7B times out on full ~15-tool turns (56% of the prompt is the tool catalog; tool-surface
  pruning exists but is embedder-driven, so a down embedder means no pruning). Lever: aggressive
  local-turn tool-surface reduction + embedder-readiness. (v1-3-8.json:1132)
- Bound guard-triggered retries on slow local routes (each rejection ~doubles turn cost). (roadmap)
- Bundled-local: a slow local model degrades gracefully instead of tripping the breaker
  (silent-failure adjacent). (roadmap)
- Clamp the context budget to the bundled host's real ctx-size + expose a `ctx_size` knob (F14).
  (roadmap)
- Bundled sidecar stop-sequences + GBNF grammar for loop/parser reliability (fidelity-adjacent —
  reduces malformed local tool-calls that LittleLamb exists to paper over). (roadmap)

*(This workstream also closes the loop on the deferred `local-only integration soak`, task #10.)*

### New — Operational / architecture debt [P1–P2]

- **launchd KeepAlive respawn** — `service stop` only SIGTERMs, launchd (KeepAlive=true) respawns
  the daemon; needs `SuccessfulExit=false` or a bootout/disable on stop. (Hit live during this
  session's soak.) (v1-1-2.json:145)
- **cmdutil.ResolveViaDaemon migration + a real boundary-test evasion** — ~28 `readLocal*` CLI
  readers do direct `state.db` reads (contention); the migration was deferred to the sanctioned
  non-REST daemon-control seam. **Live finding:** `resolveSessions` currently EVADES the
  first-party-CLI boundary test via `"%s/api/sessions"` string interpolation — inside the banned
  behavior while passing CI. Fix the evasion regardless. (v1-3-8.json:547)
- **Capability-denial guard: named termination soak gate + delete-or-keep deadline** — the
  de-fanged guard shipped observe-only and needs a bounded soak-decision, not indefinite carry.
  (v1-3-7.json:147)
- **CA5: contain the daemon + api god-packages** (extract runtime loops; inject api service
  interfaces) — the same api/daemon surface the ABORT flagged for the MCP-boot-hang and
  unauth-config issues; decomposition makes those fixes safer. (roadmap v1-3-8)
- **Cost/circuit guard caps autonomous (agency) paid spend** — a fund-safety fence adjacent to
  P2 item 22; caps runaway autonomous spend even though no fund-moving tool exists today. (roadmap)

### New — Larger architectural, own-cycle [P2]

- **Autonomic mechanic loop: conclude → recommend → ACT over the RCA instrumentation** (#31, Jon
  directive) — deferred v1.3.9 as "subsystem-scale, own release." (v1-3-9.json:274)
- **Full-codebase triple-lens audit** — the comprehensive architectural + clean-code +
  clean-architecture sweep owed as the opening activity of a release cycle (the 2026-06-10 run
  was partial/hot-paths only). A natural companion to the GA-hardening milestone. (roadmap)

### Explicitly "own release" feature scope (NOT GA blockers — tracked in roadmap.json)

Voice phone channel ("a new external channel warrants its own release + soak", gated on realtime
A/V ingestion), realtime video/audio ingestion, knowledge-graph/HippoRAG memory, tiny.place A2A,
additional yield protocols/chains, local ASR (Nemotron). Listed for completeness; these are
product expansion, not GA-readiness remediation.
