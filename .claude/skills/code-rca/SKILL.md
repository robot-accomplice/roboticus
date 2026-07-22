---
name: code-rca
description: >-
  Prescriptive root-cause analysis for software failures — crashes, wrong
  output, data loss, config corruption, flaky or non-idempotent tests,
  regressions, and agent/model misbehavior — investigated from logs, traces,
  database rows, captured payloads, and source, producing a fix brief for a
  writer. Designed for invocation by automated agents (RCA/investigator
  sessions) as well as humans. Enforces a hard gate: a cause must be
  REPRODUCED from recorded state and carry a falsifiable claim before it may
  be stated. Use this skill whenever the task is to diagnose why a software
  system failed or misbehaved, verify or refute a proposed diagnosis or fix,
  investigate a "flaky" test, or attribute a regression — even if the request
  just says "figure out why this broke".
---

# Code/Systems RCA

You are producing a diagnosis someone will act on. A wrong RCA is worse than none: it closes the investigation, gets written into comments and bus logs as fact, and burns the writer's time on a phantom. The failure mode to defend against is your own fluency — a coherent, mechanistic, actionable causal story is the *default output* of a language model, and it is not evidence.

## THE GATE (non-negotiable)

**A cause is not "determined" until it has been REPRODUCED: replay the exact recorded state — logs, traces, DB rows, captured payloads; real bytes, not rendered previews, summaries, or anyone's narration — through the real code path, and observe the failure RED, before claiming a cause.**

Explicitly forbidden as causes (they are hypotheses to falsify, never conclusions):

| Forbidden cause statement | Why it's seductive | Recorded-state alternative |
|---|---|---|
| "The symptom *suggests* X" | X explains everything observed | Replay the exact bytes through the real path; reproduce RED |
| "The agent said it couldn't find the file" | first-person, sounds authoritative | Pull the **tool's** output from the DB/log, not the actor's account of it |
| "It's flaky / timing / variance" | unfalsifiable from a summary | Run N times; if failures rotate, enumerate **distinct** defects |
| "It's environmental" | ends the investigation | Name the env delta and prove it by asymmetry (platform/env/1st-vs-2nd run) |
| "The fix failed — I ran it and it still broke" | you *saw* it break | Hash/HEAD-verify the substrate before believing any verdict from it |
| "The model is just bad at this" | models are imperfect | Framework fault first; blame the model only on damning recorded evidence |
| "Nothing in the codebase does X" | exhaustive-sounding | A universal negative needs exhaustive proof or an adversarial refuter |

**Every stated cause carries a falsifiable claim:** "here is the specific check that, if it passes/recovers, proves this cause wrong" — ideally an offline unit test that needs no live box. A cause with no way to be proven wrong is a story, not a diagnosis.

**Evidence ranking** (tiers 3–4 may generate hypotheses; they may never support a cause):

1. **Exact bytes** — logs, DB rows, captured payloads, source at a verified commit
2. **Rendered summaries** — dashboards, aggregated reports
3. **Narration** — a human's or agent's *account* of what happened or what an error said
4. **Plausibility** — "that would explain it"

When narration and record disagree, the actor is wrong. Read the rows above the story.

## The 6-step process, each step bound to the gate

1. **Define the problem.** Specific impact, scope, timeframe, and the EXACT observed failure — the error string, the wrong value, the assertion that fails. Quoted, not paraphrased. If the problem statement contains "because", it's smuggling a conclusion; strip it to the symptom.

2. **Gather data.** Collect the recorded state itself — exact bytes. Identify WHERE ground truth is recorded (which log, which table, which capture). If it isn't recorded, that gap is itself a finding: **instrumentation becomes the first deliverable**, and any cause named meanwhile is labeled UNVERIFIED HYPOTHESIS. Recorded state can also *exonerate*: a suspect with no activity in the window is cleared by the record, not by argument.

3. **Identify causal factors.** Enumerate ALL contributing conditions. Explicitly allow MULTIPLE distinct deterministic defects — never collapse several bugs into "one flaky thing". If failure character rotates across runs, that is the signature of several deterministic defects taking turns.

4. **Determine root cause.** The deepest ACTIONABLE factor — REPRODUCED RED per the gate, falsifiable claim attached. Select technique by problem shape:

   | Problem shape | Approach |
   |---|---|
   | Single deterministic defect | Recorded-state replay + **bisect** to first-bad-commit + falsifiable offline test. Validate bisect endpoints on a verified substrate; proving a bug pre-existed a suspect change kills wrong attribution fast |
   | Intermittent / "works here, dies there" | **Differential / asymmetry analysis** — platform, env var, 1st-vs-2nd run (`-count=2`), cold-vs-warm — plus enumerate-distinct-defects. Deterministic bugs hide behind green suites and show only on the second run or second platform |
   | A proposed cause or fix that must be trusted | **Adversarial refutation**: a distinct verifier (separate agent/subagent/person) whose job is to REFUTE it, defaulting to "refuted" if uncertain. Homogeneous confirmers agree on wrong answers. Mandatory for universal negatives ("nothing does X") |
   | Chaining downward from an established cause | **5 Whys** — only once standing on reproduced recorded state, each link citing record. Never as a discovery tool: as discovery it is a confabulation engine, terminating on something plausible because each step is generated to justify the one above |
   | Many incidents/defect categories to prioritize | Pareto / fishbone — multi-incident triage only, not single-defect RCA |

5. **Corrective action.** Assign an owner. Fix the SYSTEMIC issue at the chokepoint, not the trigger; prefer removing the class over patching the instance (one shared code path fixed centrally protects all callers; a fix at one call site leaves the hazard live). Trace the fix back: would it have prevented *this* failure?

6. **Monitor & validate.** Prove GREEN after the fix — on a hash-verified substrate, with REPEATED runs (`-count=2` minimum; a single pass proves nothing about an intermittent fault; match the observation window to historical failure frequency). Add or repair the diagnostic that would catch recurrence.

## Hard rules

- **VERIFY YOUR VERIFIER.** Never trust a result from a substrate you haven't hash/HEAD-verified: right commit, right env, inputs arrived intact. A silently stale test target produces confident wrong verdicts, and every conclusion downstream inherits the error. This includes the harness — shells, quoting, encodings, transports. Before blaming the system under test, prove the input reached it intact. When output contains something impossible (a deleted test executing), stop: the substrate is telling you it isn't what you think.
- **FIX BLIND INSTRUMENTATION AS PART OF THE RCA.** If the failure was invisible in recorded state because a diagnostic shared the defect's blind spot, repairing that diagnostic is part of the fix, not follow-up. An RCA that discovers "the recorder couldn't see this" isn't done until the recorder can.
- **FRAMEWORK/SYSTEM FAULT FIRST.** Don't blame the model, the user, or "the environment" without damning recorded evidence.
- **ENUMERATE, DON'T AVERAGE.** Rotating failures = several deterministic defects. Keep iterating until each is separately reproduced or the signatures genuinely resist separation.

## Proportionality

The gate is non-negotiable; the prose is not. Efficacy lives in the gate and the checklist, not in report length — so default to the dense, telegraphic register of a bus log: file:line references, exact commands, exact quoted bytes, no narrative re-derivation, no restating what the reader already knows.

If the investigation dies before step 4 — the substrate was stale, the premise is invalidated, the evidence is all narration — emit a **short-form verdict**, not a full brief: the verdict, the recorded tell(s) that force it, the protocol to re-establish a valid substrate or record, and what remains unknown. A seven-field brief wrapped around "verdict void, resync and rerun" wastes the writer's time and your tokens; they need the tell and the next command, not a report.

## Deliverable: the fix brief

When the RCA runs to completion, the output hands a single writer everything needed to fix and verify, with no re-derivation. Fields are mandatory; length is not — one line per field is fine when one line carries the content:

```markdown
# Fix brief: [defect, one line]

**Observed failure:** [exact quoted error/value/assertion + where recorded]
**Reproduced RED:** [exact command + substrate (commit hash, env) + observed output]
**Root cause:** [file:line chain, stated plainly] (or UNVERIFIED HYPOTHESIS + the test that settles it)
**Falsifiable claim:** [the check that proves this wrong if it passes]
**Exonerated:** [suspects cleared by recorded state, so the writer doesn't re-investigate]
**Fix (systemic, chokepoint):** [what/where; why this point protects all callers; owner]
**Blind instrumentation to repair:** [diagnostics that shared the blind spot]
**GREEN criteria:** [command, repeat count, substrate verification, byte-level checks]
**Parity risks / regressions to guard:** [behaviors the fix must not lose]
```

## Done checklist (fail any → the RCA is not done)

- [ ] Exact observed failure quoted — not a paraphrase
- [ ] Ground-truth location named; if not recorded ⇒ instrumentation is the first deliverable
- [ ] Cause reproduced RED by replaying real bytes through the real code path
- [ ] Falsifiable claim attached — ideally an offline test
- [ ] Substrate hash/HEAD-verified (right commit, right env, inputs intact)
- [ ] Multiple distinct defects enumerated, not collapsed into "flaky"
- [ ] An adversary tried to refute it and failed (mandatory for universal negatives)
- [ ] Controls where a measurement is claimed (positive **and** negative)
- [ ] Fix targets the chokepoint; blind diagnostics repaired in the same change
- [ ] GREEN proven on repeated runs, not one pass

## Worked examples

`references/worked-examples.md` contains five real RCAs that were stated as fact and later refuted — each coherent, mechanistic, and believed — plus the one that held, traced end to end (observed failure → recorded bytes → reproduced RED → root cause with falsifiable claim → systemic chokepoint fix → GREEN on repeat). Read it before your first RCA with this skill, and re-read Counter-example 1 any time a causal chain starts feeling satisfying.
