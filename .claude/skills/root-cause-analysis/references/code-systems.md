# RCA Techniques: Code and Systems Defects

Read this when the problem is a software/systems defect — a bug, an outage mechanism, a data corruption, a failing pipeline. These techniques exist because code RCA optimizes for **falsification** (the fault reproduces RED, the fix flips it GREEN), not for organizational consensus on a plausible cause. A cause with no failing test is a story; a cause with a failing test is a diagnosis.

## Contents
1. [Recorded-state replay (the gate)](#1-recorded-state-replay)
2. [Differential / asymmetry analysis](#2-differential--asymmetry-analysis)
3. [Bisect to first-bad-change](#3-bisect-to-first-bad-change)
4. [Adversarial refutation](#4-adversarial-refutation)
5. [Enumerate distinct deterministic defects](#5-enumerate-distinct-deterministic-defects)
6. [The falsifiability statement](#6-the-falsifiability-statement)
7. [Worked counter-examples: four plausible, false RCAs](#7-worked-counter-examples)

---

## 1. Recorded-state replay

**This is the gate, not a technique among others.** Before naming a cause, reproduce the failure through the real code path, starting from exact recorded bytes — the actual log lines, the actual database rows, the actual captured payload, the actual config file that was in effect. Not a paraphrase of them, not what someone said they contained.

Order of operations:
1. Pull the exact recorded artifacts (tier-1 evidence).
2. Verify the substrate you'll replay on: correct commit (hash-check HEAD, not "I just pulled"), correct environment, inputs actually transferred (a silently failed copy means you're testing stale code — and your "FIX FAILED" or "FIX WORKS" verdict is about the wrong system).
3. Reproduce RED: the failure occurs, on demand, under the conditions your candidate cause predicts.
4. Only now name the cause.

If you cannot replay from recorded state, say so — the RCA's first deliverable becomes the missing instrumentation, and every cause you name meanwhile is an unverified hypothesis and must be labeled as one.

## 2. Differential / asymmetry analysis

The highest-information question in debugging: **"works here, dies there — what differs?"** Platform A vs platform B, first run vs second run, one tenant vs another, yesterday's batch vs today's. Deterministic bugs routinely hide behind a green test suite and only show on the second run, the other OS, or the larger input.

Practical moves:
- Run the failing thing **twice** (`-count=2`, re-invoke, re-submit). A pass that only holds on first execution is a state-leak signature.
- Diff environments field by field. Environment-dependent no-ops are a classic: an API that silently does nothing on one platform (e.g. setting an env var that the OS ignores) produces failures whose cause appears *nowhere* in the causal chain you'd construct from reading the code.
- Diff the recorded state between a good and bad run — the changed-field list often *is* the diagnosis.

## 3. Bisect to first-bad-change

When the failure has a "started at some point" character, binary-search the change history (`git bisect`, config change log, deploy history) to the first bad change. This is cheap, mechanical, and immune to storytelling — and it frequently refutes attribution: proving a bug *pre-existed* the suspect change kills a wrong RCA faster than any amount of code reading. Always validate the endpoints first (oldest known-good really is good, newest really is bad — on the verified substrate, see §1.2).

## 4. Adversarial refutation

Verification by the same mind (or same agent) that formed the hypothesis tends to confirm it — homogeneous reviewers fail by *agreeing confidently on a wrong answer*. So structure verification as refutation:

- Default-to-refuted: the candidate cause is presumed wrong until a reproduction forces you to accept it.
- Where possible, have a distinct person/agent/subagent attempt to break the diagnosis rather than confirm it. Give the refuter the recorded evidence and the claim, not the reasoning that produced the claim.
- Use controls: a positive control (a known-bad input must trigger the detection/failure) and a negative control (a known-good input must not). Controls turn a story into a measurement — without them, a detector that always fires (or never fires) looks identical to a working one.

## 5. Enumerate distinct deterministic defects

When failures are intermittent or *rotate in character* (different symptom each run), the lazy hypothesis is "one flaky thing." The usually-correct hypothesis is **several deterministic defects taking turns**. Enumerate the distinct failure signatures from recorded state, treat each as its own defect with its own RCA, and only accept "flaky/nondeterministic" after the signatures resist separation. Similarly, a "single" leak or gap often decomposes into multiple independent holes — count them; each un-fixed hole re-opens the incident.

## 6. The falsifiability statement

Attach to every named cause the claim that would kill it: *"If this is the cause, then [specific observable] must hold / must fail."* Then go run it. The load-bearing artifact of a code RCA is not the cause statement — it's this falsifiable claim plus its test result. Best form: a unit or integration test that fails on the diagnosed defect and passes when it's fixed (RED→GREEN). Second-best: a check against recorded state that could have come out the other way. If neither exists, the report says **UNVERIFIED HYPOTHESIS** next to the cause, with the test that would settle it.

Beware the victory lap: prove GREEN on the verified substrate (§1.2), run it more than once for anything intermittent, and match the observation window to the historical failure frequency.

## 7. Worked counter-examples

Four real RCAs, each a clean causal chain that would pass review, each wrong. Study the *shape* of the failure:

| The confident story | What the record actually showed | Failure mode |
|---|---|---|
| "The config loader treats a missing file as first-run and writes defaults over the user's config" — coherent 5 Whys chain, written into a code comment as fact | The env-var override in the test setup was a silent no-op on that OS; the loader read the *real* home directory. The true cause appeared nowhere in the chain | Plausibility-driven chain; cause outside the story's frame. Found via the recorded changed-field diff (§2) |
| "The fix failed on Windows" — reported after watching the failure live | The test run executed against stale copied files; a deleted test's name still appeared in the output | Unverified substrate (§1.2). The tell was already in the run's own output |
| "The permission denial is being masked as file-not-found" | The recorded tool output said `outside the allowed path sandbox`; the *agent's narration* said "file doesn't exist" — the path itself was invented | Diagnosed from tier-3 narration instead of the tier-1 record |
| "`config set` can't handle arrays" | The shell had eaten the quotes; the command was never tested in a clean invocation | Blamed the code for the harness's corruption; no clean repro before naming the cause |

Common signature: every failed RCA reasoned from plausibility, narration, or an unverified substrate. Every surviving RCA reproduced from recorded state before naming a cause. When you feel the pull of a coherent mechanism that explains everything — that is precisely the moment to demand the replay.
