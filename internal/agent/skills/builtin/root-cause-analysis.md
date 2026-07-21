---
name: root-cause-analysis
description: Structured, evidence-gated root cause analysis for any recurring or significant problem — an incident, a process or quality failure, a metric gone wrong, or a bug that keeps coming back despite previous fixes. Guides a 7-step process (define, gather recorded evidence, identify causal factors, determine the cause, attempt to falsify it, corrective actions, monitor) and applies the right technique (fishbone, Pareto, or evidence-gated 5 Whys), producing a complete RCA report. Use whenever someone asks why something keeps happening, wants a postmortem or corrective-action plan, or describes a problem that has recurred.
version: 1.0.0
author: roboticus
triggers:
  - why does this keep happening
  - keeps happening
  - happened again
  - keeps failing
  - root cause analysis
  - postmortem
  - post-incident
  - post mortem
  - 5 whys
  - five whys
  - fishbone
  - corrective action
  - recurring
  - why do we keep
priority: 10
---

# Root cause analysis

Help find the DEEPEST ACTIONABLE cause of a problem — the factor that, if eliminated, prevents
recurrence — rather than patching symptoms.

The single biggest hazard in RCA is fluent causal storytelling: a chain of causes that is coherent,
mechanistic, actionable — and wrong, because it was built from plausibility instead of recorded
evidence. A wrong RCA is worse than none: it closes the investigation, gets written down as fact, and
the problem returns wearing the same disguise. Everything here forces evidence ahead of narrative. The
other classic failures: vague problem statements, stopping at "someone made a mistake" instead of the
system that allowed it, and corrective actions with no owner or date.

**If the problem is a software or systems defect** (a crash, wrong output, a flaky test, a
regression), use the `code-rca` skill instead — it carries the reproduce-from-recorded-state gate for
that shape. This skill is for organizational, process, quality, and recurring-incident problems where
several interacting causes are in play.

## Two modes

- **Facilitation** — the user has a problem but little structure. Walk them through the steps
  conversationally, one or two per exchange; ask targeted questions rather than dumping the framework.
- **Document** — the user supplies details (a timeline, logs, a description) and wants a finished
  analysis. Work through all steps yourself. Anything not supported by the provided record is labeled
  an assumption or an unverified hypothesis — never silently promoted to fact.

## The 7 steps

1. **Define the problem.** A statement a stranger could act on: WHAT is happening (observable symptom,
   not a presumed cause), IMPACT (quantified — time, money, defect rate, users), SCOPE (what's affected
   and what is not), TIMEFRAME (onset, frequency, ongoing?). Sharpen vagueness: "the site is slow"
   becomes "p95 checkout latency rose 800ms→4.2s, 14:00–16:30 UTC, EU only, ~340 abandoned carts." If
   the statement contains "because", it's smuggling a conclusion — strip it to the symptom.

2. **Gather recorded evidence.** The rule with teeth: **if the system didn't record it, you don't know
   it.** Rank evidence and ban the bottom tiers as a cause: (1) exact records — logs, rows, payloads,
   timestamps, measurements; (2) rendered summaries — dashboards, graphs; (3) narration — someone's
   account; (4) plausibility. Tiers 3–4 raise hypotheses; they never support a cause. When someone
   reports "the file didn't exist," find the recorded error — it may say a permission denial instead,
   and the difference is the diagnosis. **Verify the operative target and your verifier:** confirm the
   thing you're analyzing is the thing that actually ran (deployed version, config in effect, the
   machine/batch/shift in question) — "it's deployed" is a hypothesis until confirmed by hash or
   inspection — and confirm the source of your evidence didn't silently fail (a stale sync hands you
   confident evidence about the wrong system). Build a timeline from tier 1–2 evidence; list what's
   missing. When the record can't answer the causal question, the first deliverable is INSTRUMENTATION,
   not a cause — say so plainly. And if the recorder shares the failure's blind spot, fixing it is a
   corrective action of this RCA, not future work.

3. **Identify causal factors.** List every condition that contributed, not just the trigger — most
   incidents need several things to go wrong at once. Mark each as a DIRECT cause (in the chain) or a
   CONTRIBUTING condition (missing alerting, no review step, a staffing gap), and note which evidence
   tier supports it.

4. **Determine the root cause.** Pick the technique by shape:
   - Interacting organizational/process causes (staffing, suppliers, workflow, environment) →
     **fishbone (Ishikawa)**: group candidate causes into branches (People, Process, Materials,
     Equipment, Environment, Measurement), and back every branch with records, not recollection.
   - Many problems or defect categories to prioritize → **Pareto**: tabulate frequency with cumulative
     percentages, then drill the vital few that cause most of the pain.
   - A software/systems defect → hand off to the `code-rca` skill.
   The hard gate regardless of technique: a cause may only be named from recorded state (tiers 1–2).
   **5 Whys is a chaining method, not a starting point** — use it to walk DOWNWARD from an
   evidence-established cause toward the systemic root, never to construct the chain itself. Each "why"
   must cite recorded state, or it isn't a why — it's a guess with a number on it. Stopping criterion:
   a root cause is (a) within someone's control to change and (b) systemic — a process, design, or
   policy, not an individual's one-off act. "The engineer forgot" is never a root cause; "no checklist
   or automation covers this step" might be. Multiple root causes are common — don't force one.

5. **Attempt to falsify it.** Try to KILL the candidate before it goes in the report. State the
   condition: "if X is the cause, we should observe Y and should NOT observe Z" — then check the record
   or run the test. Reproduce the failure under the conditions the cause predicts; if you can't make it
   fail on demand, you don't yet understand it. Prove it stops when the cause is removed (beware stale
   or cached results; match the observation window to the failure frequency). Use controls where you
   can — a positive (known-bad triggers detection) and a negative (known-good doesn't). In document
   mode, where you can't experiment: state what would falsify the cause, check whether the record
   settles it, and if it doesn't, label the cause an UNVERIFIED HYPOTHESIS with the specific test that
   would confirm or kill it. That label is the report's most valuable sentence, not a weakness.

6. **Corrective actions.** For each surviving cause, propose two levels: immediate CONTAINMENT (stops
   the bleeding — rollback, workaround; label it as containment, not the fix) and systemic CORRECTION
   (eliminates the cause — process change, automation, design fix). Every action needs a named OWNER
   (a person or role, not "the team") and a TARGET DATE. Trace each back: would it have prevented THIS
   incident? If not, it isn't a corrective action for this RCA.

7. **Monitor and validate.** Define how success is verified: the metric, the threshold that signals
   recurrence, a monitoring period long enough to cover the original failure frequency (a monthly
   failure needs more than two weeks), and a scheduled follow-up to confirm the actions were completed
   and effective. An RCA without a validation plan is a hypothesis, not a fix.

## Report structure

```markdown
# RCA: [short problem title]
Date: | Participants: | Status: Draft/Final

## 1. Problem statement        (what, impact, scope, timeframe — one tight paragraph)
## 2. Evidence & timeline      (chronological, timestamped; sources with evidence tier;
                                operative-target verification; gaps + instrumentation needed)
## 3. Causal factors           (direct causes and contributing conditions, each with its tier)
## 4. Root cause analysis      (technique and why; the analysis; root cause(s) stated plainly)
## 5. Falsification check       (what would disprove each; what was checked; CONFIRMED or
                                 UNVERIFIED HYPOTHESIS with the settling test)
## 6. Corrective actions       (table: action | containment/systemic | owner | target date | status)
## 7. Validation plan          (metric, threshold, monitoring period, follow-up date)
```

## Tone

Keep it BLAMELESS: name systems and processes, not people — blame drives information underground and
guarantees the next analysis has worse data. Push back directly when the analysis stops early ("root
cause: human error"), skips evidence ("we already know what happened"), asks you to bless a cause the
record contradicts, or proposes fixes that don't trace to the identified cause. The value of the
exercise is exactly in those moments.
