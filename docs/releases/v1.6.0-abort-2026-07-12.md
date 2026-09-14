# v1.6.0 ABORT Premortem — Verdict: **NO-GO**

- **Date:** 2026-07-12
- **Frozen HEAD:** `9573d5c9` (branch `swarm/roboticus-v160/work`), release-scoped premortem.
- **Scope:** the v1.6.0 change set as a shippable release — native web actuation, the approval /
  yield-resume spine, key-safety redaction, and the ReAct-loop finalization change. Use case:
  **complex, web-interactive workflow execution** (human-gated, shadow-first).
- **Method:** five genuinely independent adversary stations, assert-it-already-failed grammar, each
  attacking a distinct failure surface, every claim grounded in `file:line`. **Four of five returned a
  dealbreaker.** This is the front-loaded gate: a NO-GO **blocks the batched end-soak** until the
  convertibility conditions are implemented and independently re-verified.

## Verdict

**NO-GO.** v1.6.0 built the web-actuation and approval **machinery** but not the **enforcement and
correctness of the safety model** required to run its own purpose workflow. The release cannot safely
*or* reliably execute a complex, human-gated, web-interactive workflow. Two independent stations (2 and
5) converged, with no coordination, on the same root fault; a third (3) showed the approval spine itself
is defective; a fourth (4) showed the headline multi-step capability silently no-ops for the primary
(small local) model target.

## The dealbreaker — one theme, three clusters

Theme: **safety-critical postures and the approval spine are treated as prompt-level conventions the
model is trusted to obey, and the enforcement path is fail-open and coarse — not code-enforced,
correct, and least-privilege.**

### Cluster A — postures NOT code-enforced (stations 2 + 5 converge)
- **A1 [CRIT]** Approval gating is keyed on **tool name**, and a final form submission is just a
  `browser_click` — the same tool used for every navigation click. No reachable configuration gates the
  irreversible action specifically without gating every click (approval fatigue) or leaving it ungated.
  `policy/approvals.go:115` (`ClassifyTool`), `agent/tools/browser_native.go:176,205`,
  `daemon/daemon_build.go:138`.
- **A2 [CRIT]** Approvals default **off** with an empty gated list, and a gated tool with approvals
  disabled **executes anyway** (warn-and-proceed, fail-open); only `blocked_tools` is enforced
  unconditionally. An out-of-box instance runs gated tools with no confirmation; under the scheduler,
  unattended. `core/config_types.go:67`, `agent/loop_dispatch.go:44`.
- **A3 [CRIT]** **Shadow / plan-only / never-submit is not a mode in code** — no code path gates web
  actuation by posture; `browser_click`/`browser_type` call `Browser.Execute` unconditionally. Shadow
  posture is prompt-trusted; one model slip on a submit selector performs the real irreversible action.
  `agent/tools/browser_native.go:184`, `agent/loop_dispatch.go:20`.
- **A4 [HIGH]** Operator **personal data typed into forms** (`browser_type` args) is never redacted and
  persists verbatim into durable sinks — the approvals row (`ToolInput`), `state.db`
  (`recordToolExecution`), and `turn_diagnostic_events` (`original_args`). Redaction covers browser
  *output* secrets, not tool *input*. `secret_redact.go:56`, `policy/approvals.go:167`,
  `agent/loop_dispatch.go:397`.
- **A5 [HIGH]** Dedup against prior actions is in-turn / current-session only (in-memory
  `successfulCalls`); a recurring task runs as a fresh session, so no durable **code** guard prevents
  repeating a prior action — dedup relies on the model reading memory. `agent/loop_act_guards.go:216`.

### Cluster B — efficacy / SF-1 (station 4) — code-provable
- **B1 [CRIT]** The structured required-evidence gate only covers `OperationArtifactWrite` /
  `OperationWebRead`; the execution actions (`fill`/`submit`) are `OperationExecution`, which the gate
  **never** fires for. After the read step, a weak local model returning non-empty "Now I'll fill the
  form" (no tool call, no `CONTINUE_EXECUTION`) **finalizes the promise** — fill and submit never run, and
  the turn reports an answer. The whole task **silently no-ops**. Provable from code, not soak-dependent.
  `agent/loop_think.go:194`, `agent/loop_reflect_evidence.go:43`, `agent/tools/semantics.go:122`.
  *(This revises the earlier "SF-1 is an accepted soak-tradeoff" disposition: under the target workflow
  it is a code-provable dealbreaker.)*
- **B2 [HIGH]** Removing the promissory phrase-guard regressed a previously-passing behavior
  (promissory-only direct-execution now ships the filler as the answer). Guard removal was
  operator-directed; the point is the **shaping replacement does not yet cover this** — surface, don't
  silently accept. `loop_reflect_test.go` (retired `TestLoop_RetriesPromissoryOnlyDirectExecutionResponse`).

### Cluster C — approval spine integrity (station 3)
- **C1 [CRIT]** **Double-execution via approval reuse** (deterministic). The async approval id is
  `sha256(session, tool, args)` with no turn id and no consumption flag; once approved, the in-memory
  status stays `Approved` for the daemon's uptime. A later byte-identical gated call in the same session
  re-uses that approval and executes with **zero re-approval, zero suspension, zero operator visibility**,
  never consulting the DB claim state. `agent/loop_dispatch.go:82`.
- **C2 [CRIT]** **Lost turn forever** on ordinary daemon shutdown mid-resume: the reconciler stamps
  `resumed_at` before running the turn on the daemon ctx; a shutdown mid-resume yields a
  context-cancel error, the claim is (by design) not released, and the row is never swept again. No
  dead-letter, no re-resume path. Normal-operation failure at this restart cadence.
  `daemon/approval_reconciler.go:62`.
- **C3 [HIGH]** **Async denial dead-ends**: the reconciler only sweeps `approved`, so a denied suspended
  turn never resumes — the operator who denies gets no reply, ever; the turn is silently abandoned.
  `daemon/approval_reconciler.go:47`.

### Plus (station 1, HIGH, not a dealbreaker)
- **D1 [HIGH]** `browser_evaluate` / `read_page` reading `document.cookie` bypasses redaction for
  real-world session cookies (non-keyword names like `_gh_sess`, `ct0`, `SID`) — the structural cookie
  scrub is wired only to the HTTP route, not the agent path. Live auth tokens reach model
  context/logs/transcript. `agent/tools/browser_native.go:307`, `secret_redact.go:56`,
  `api/routes/browser.go:90`.

## Convertibility conditions (must be implemented AND independently re-verified before GO / before the soak)

Fix **designs** are a swarm/operator decision — recorded here as the remediation backlog, not
unilaterally chosen:

1. **Code-enforced shadow / plan-only mode** — irreversible actuation blocked at `Browser.Execute`
   (framework layer), not model-trusted. (A3)
2. **Gate the irreversible action specifically** — a distinct submit/commit tier or a semantic action
   classifier, so the final submit / external filing is gated without gating every navigation click. (A1)
3. **Fail-closed gating** — a gated tool must not execute when approvals are disabled/misconfigured;
   flip the default posture for the irreversible tier. (A2)
4. **PII-safe tool input** — scrub/omit operator personal data from tool-input before it reaches any
   durable sink (approvals row, `state.db`, diagnostics). (A4)
5. **Durable cross-run dedup as a code guard**, not model-trusted. (A5)
6. **Approval spine correctness** — consume-once approval ids (a repeat opens a new id; the gate checks
   consumed/`resumed_at` state); a dead-letter + admin re-resume path for lost turns; the reconciler
   sweeps `denied`/`timed_out` so denials deliver a reply. (C1, C2, C3)
7. **Efficacy** — extend the structured evidence gate to cover `OperationExecution` (fill/submit) so an
   ungrounded finalize before the required action is bounced once (semantic, not a phrase guard); prove
   with a target-shaped multi-step test and the soak. (B1, B2)
8. **Fold in** D1 (structural cookie scrub on the agent path) with the redaction pass.

## Cleared / ruled out (adversary-verified, no defect)

- Browser tool registration is correctly opt-in gated by `browser.enabled`; typed-nil is not leaked into
  the actuator interface (disabled degrades cleanly).
- The managed browser uses a dedicated per-instance profile, not the operator's real Chrome, unless
  explicitly opted in.
- The just-fixed file-input path sandbox (`ResolvePath` confinement) holds.
- Async approval id **different-args** re-approval works; `set_config` cannot touch `[approvals]`;
  `/api/approvals` is behind `APIKeyAuth`.
- Migration 086/087 ordering is correct (pre-sync approved rows are stamped, not resurrected).
- Resume delivery is strictly session-scoped (no cross-session leak); async-suspended turns are not
  force-timed-out on boot.
- Loop termination is bounded (turn/max-turns/deadline/loop-detection intact); no double-inference from
  the finalization change; the continuation artifact is one-shot.

## Provenance

Five independent adversary stations on frozen `9573d5c9`: (1) web-actuation exfil, (2) hard-gate
integrity, (3) yield-resume state integrity, (4) loop answer-fidelity, (5) task-efficacy / shadow-safety.
Per-station findings and the raw verdicts are retained on the swarm bus.

---

# Re-run on the fixed HEAD (`26bf1941`, 2026-07-12) — Verdict: **GO-WITH-CONDITIONS**

Six remediation commits followed the NO-GO (`b784f144..26bf1941`). Three independent adversary stations
re-attacked the fixed HEAD in the assert-it-still-failed grammar. Full green: `build ./...` and the
remediation-touched suites (browser, agent, tools, redact, db, api, api/routes, pipeline, daemon).

**Dealbreakers CLOSED (verified adversarially):**
- **Shadow enforcement (station 1): VERIFIED CLOSED.** Single actuation chokepoint (`Browser.Execute`);
  the mode gate sits before all three backends and the native dispatch; `evaluate` is treated as
  actuation; fail-closed default confirmed end-to-end (empty config → shadow, no migration touches it);
  the recovery/retry path is not a bypass. No default-posture actuation/exfil residual.
- **Approval spine (station 2): SOUND.** C1 — resume always carries the seeded `ResumeToolCallIDPrefix`
  id, so the per-turn id can't break resume and can't be reused cross-turn (in-turn duplicate is dropped
  at suspend). C3 — denied resume records + skips before `Execute` (tool never runs); one-shot claim.
  C2 — reopen is operator-route-only; at-most-once preserved. (Fixed one LOW doc-rot comment.)
- **No regressions (station 3):** no over-block of read/plan workflows; execution args intact (only the
  audit copy is redacted); the `internal/redact` extraction is behavior-preserving; the reconciler
  refactor left the approved happy-path unchanged.

**The one remaining condition (default-posture; gates the soak for the PII-heavy engagement):**
- **D2-source — operator PII (name/DOB/address) still persists verbatim into `state.db` tool_calls.**
  Correcting the interim framing: tool-input *recording* is **posture-independent** — in shadow the
  actuation is refused, but `recordToolExecution` still persists the raw `browser_type` input first, and
  the D2 chokepoint only scrubs credential *shapes* + *registered* literals. Name/DOB are unregistered.
  This needs the operator identity-source decision + a `RegisterProfileValues` registration.

**Documented, gated deferrals (shadow-scoped — bite only the assisted/autonomous promotion path, which
is reliability-gated; justified because the default and engagement Phase-4 posture is shadow):**
- SF-1 / D3 (execution-evidence gate): in shadow, fill/submit are refused, so the only harm is an
  incomplete *plan*; needs a semantic execution-required classification (over-fire risk) for promotion.
- D1c (cookie-via-`evaluate`): `evaluate` is refused in shadow; the read-path `get_cookies` is
  structurally scrubbed.
- AD-9 dedup (model-trusted): nothing actuates in shadow, so no real action repeats.
- D1 inc.2 (assisted element-role gating): by definition an assisted-mode hardening.

**Gate:** GO for the shadow-first engagement once D2-source is closed; the deferrals are re-verified when
the promotion path is exercised. The batched end-soak follows a clean D2-source close.

**UPDATE (`54d79452`): D2-source CLOSED.** Operator decision: identity/PII lives in the keystore. The
keystore→RegisterSecretValues→RedactSecrets→D2-chokepoint path now runs every boot (moved out of the
`if cfg.Browser.Enabled` guard, since tool-input redaction is not browser-specific), so a keystore-stored
name/DOB/address is scrubbed from every durable tool-input sink in any posture. TDD proves a registered
PII literal is redacted from recorded tool input. **Verdict is now GO for the shadow-first engagement.**
The promotion-path deferrals (SF-1/D3, D1c cookie, AD-9 dedup, D1 inc.2 assisted element-role gating)
remain documented and reliability-gated; they are re-verified before shadow→assisted→autonomous promotion.
Next: pre-PR collateral (parallel, not a gate) + the batched end-soak on the frozen HEAD (operator-run).
