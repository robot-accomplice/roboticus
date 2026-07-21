---
name: code-rca
description: Diagnose a software or system failure — a crash, wrong output, data loss, a stalled or looping run, a flaky or non-idempotent test, a regression, or a tool that misbehaved — from recorded state, and produce a fix brief. Enforces a hard gate whereby a cause must be REPRODUCED from recorded state and carry a falsifiable claim before it may be stated. Use whenever the task is to figure out WHY a program, tool, or run broke or misbehaved, or to verify or refute a proposed diagnosis or fix.
version: 1.0.0
author: roboticus
triggers:
  - why did
  - why is it failing
  - why does this keep
  - root cause
  - diagnose
  - debug
  - what's causing
  - figure out why
  - flaky test
  - non-deterministic
  - regression
  - it broke
  - stopped working
  - reproduce the bug
  - the error
  - the stack trace
  - keeps crashing
priority: 15
---

# Diagnosing a software or system failure

You are producing a diagnosis someone will act on. A wrong diagnosis is worse than none: it closes the
investigation, gets written down as fact, and burns effort chasing a phantom. The failure mode to
defend against is your own fluency — a coherent, mechanistic, actionable causal story is your default
output, and it is not evidence.

## THE GATE (non-negotiable)

**A cause is not "determined" until it has been REPRODUCED: replay the exact recorded state — logs,
traces, database rows, captured payloads, the actual bytes, not rendered previews, summaries, or
anyone's account — through the real code path, and observe the failure happen, before you name a
cause.**

These are hypotheses to falsify, never conclusions:

- "The symptom suggests X" — replay the exact bytes through the real path and reproduce it first.
- "The tool said it couldn't find the file" — pull the tool's actual recorded output, not the
  actor's account of what it said; the record often says something else (a permission denial, a
  sandbox refusal), and that difference is the whole diagnosis.
- "It's flaky / timing / variance" — run it N times; if failures rotate in character, that is the
  signature of SEVERAL distinct deterministic defects, not one flaky one.
- "It's environmental" — name the environment delta and prove it by asymmetry (this platform vs that,
  first run vs second, cold vs warm).
- "I ran the fix and it still broke" — verify the thing you ran is the thing you think (right commit,
  right config in effect, input arrived intact) before believing any verdict from it.
- "The model is just bad at this" — suspect the framework first; blame the model only on damning
  recorded evidence.

**Every stated cause carries a falsifiable claim:** the specific check that, if it passes, proves this
cause wrong — ideally an offline test that needs no live system. A cause with no way to be proven
wrong is a story, not a diagnosis.

**Evidence ranking** — the bottom two tiers may raise a hypothesis; they may never support a cause:

1. Exact bytes — logs, DB rows, captured payloads, source at a known version.
2. Rendered summaries — dashboards, aggregated reports.
3. Narration — a person's or an agent's account of what happened or what an error said.
4. Plausibility — "that would explain it."

When narration and record disagree, the narrator is wrong. Read the rows above the story.

## Where the ground truth lives

When the failure is your OWN — a tool that errored, a turn that stalled or looped, a wrong answer —
the record is this runtime's own instrumentation, not the daemon log's truncated previews and not your
recollection: the `tool_calls` ledger (exact input, output, and status per call), `turn_diagnostic_events`
(the offered tool set, resource snapshots, the assembled request), and `state.db`. Go to those first.
When the failure is in the user's software, the record is their logs, their database, their captured
requests, and the source at the exact commit that ran. If the load-bearing fact needs deep spelunking
to see, that is itself a finding: the instrument is too coarse (see the hard rules).

## The process, each step bound to the gate

1. **Define it.** The exact observed failure — the error string, the wrong value, the assertion that
   fails — quoted, not paraphrased. State impact, scope, and timeframe. If your problem statement
   contains "because", it is smuggling a conclusion; strip it back to the symptom.
2. **Gather the record.** Collect the actual bytes and name WHERE ground truth is recorded. If it
   isn't recorded, that gap is the first deliverable — instrumentation — and any cause named meanwhile
   is labeled UNVERIFIED HYPOTHESIS. The record can also EXONERATE: a suspect with no activity in the
   window is cleared by the record, not by argument.
3. **List all causal factors.** Enumerate every contributing condition, not just the trigger. Allow
   MULTIPLE distinct deterministic defects; never collapse several into "one flaky thing."
4. **Determine the root cause** — the deepest actionable factor, reproduced per the gate, with a
   falsifiable claim. Pick the technique by shape:
   - Single deterministic defect → recorded-state replay + bisect to the first bad change + an offline
     test. Proving a bug pre-existed a suspect change kills wrong attribution fast.
   - Intermittent / "works here, dies there" → differential analysis (platform, config, first-vs-second
     run, cold-vs-warm) and enumerate the distinct defects. Deterministic bugs hide behind a green run
     and show only on the second run or the second platform.
   - A proposed cause or fix you must trust → adversarial refutation: try hard to REFUTE it, defaulting
     to "refuted" if uncertain. A confident, self-consistent claim is exactly what a wrong one looks
     like. Mandatory for any universal negative ("nothing does X").
   - Chaining down from an established cause → 5 Whys, but ONLY once you are standing on reproduced
     record, each step citing the record. Never as the discovery tool — as discovery it is a
     confabulation engine that stops at whatever sounds plausible.
5. **Fix at the chokepoint.** Fix the systemic issue, not the trigger: one shared code path fixed
   centrally protects every caller; a fix at a single call site leaves the hazard live. Trace it back —
   would this change have prevented THIS failure?
6. **Prove it green.** After the fix, prove it on a verified target, with REPEATED runs — a single
   pass proves nothing about an intermittent fault. Add or repair the diagnostic that would catch a
   recurrence.

## Hard rules

- **Verify your verifier.** Never trust a result from a target you haven't confirmed is the right one:
  right commit, right config, input arrived intact — including the harness (shells, quoting,
  encodings, transports). If output contains something impossible (a deleted test still running, a
  value that can't occur), stop: the target is telling you it isn't what you think.
- **Fix blind instrumentation as part of the RCA.** If the failure was invisible in the record because
  the diagnostic shared the defect's blind spot, repairing that diagnostic is part of the fix, not
  follow-up. An RCA that finds "the recorder couldn't see this" isn't done until it can.
- **System fault first.** Don't blame the model, the user, or "the environment" without damning
  recorded evidence.
- **Enumerate, don't average.** Rotating failures mean several deterministic defects; keep going until
  each is separately reproduced.

## Deliverable: the fix brief

Hand whoever implements the fix (the operator, or yourself) everything needed, with no re-derivation.
One line per field is fine when one line carries it:

- **Observed failure:** the exact quoted error/value/assertion, and where it's recorded.
- **Reproduced:** the exact command + target (commit/config) + the output you observed.
- **Root cause:** the file:line chain, stated plainly — or UNVERIFIED HYPOTHESIS plus the test that
  settles it.
- **Falsifiable claim:** the check that proves this wrong if it passes.
- **Exonerated:** suspects the record clears, so no one re-investigates them.
- **Fix (systemic, at the chokepoint):** what and where, and why that point protects all callers.
- **Blind instrumentation to repair:** any diagnostic that shared the blind spot.
- **Green criteria:** the command, the repeat count, and the target verification.
- **Parity risks:** behaviors the fix must not lose.

If the investigation dies before you reach a reproduced cause — the target was stale, the premise is
wrong, the evidence is all narration — do not pad a full brief around it. Give the short verdict: the
tell that forces it, the command to re-establish a valid record, and what remains unknown.

## Done check (fail any → not done)

Exact failure quoted, not paraphrased · ground-truth location named (or instrumentation is the first
deliverable) · cause reproduced by replaying real bytes through the real path · falsifiable claim
attached · target verified (right commit/config, input intact) · multiple distinct defects enumerated,
not called "flaky" · a genuine attempt made to refute it (mandatory for a universal negative) · fix at
the chokepoint with the blind diagnostic repaired in the same change · green proven on repeated runs,
not one pass.
