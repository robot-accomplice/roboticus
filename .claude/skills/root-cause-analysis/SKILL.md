---
name: root-cause-analysis
description: >-
  Facilitate a structured, evidence-gated Root Cause Analysis (RCA) for any
  recurring or significant problem — engineering incidents, manufacturing
  defects, process failures, quality issues, customer churn, missed deadlines,
  or business metrics gone wrong. Guides a 7-step process (define, gather
  recorded evidence, identify causal factors, determine root cause, attempt to
  falsify it, corrective actions, monitor) and applies the right technique
  (Fishbone/Ishikawa diagram, Pareto analysis, or evidence-gated 5 Whys),
  producing a complete RCA report. Use this skill whenever the user asks "why
  does this keep happening", wants a root cause analysis, post-incident
  analysis, postmortem cause analysis, 5 Whys, fishbone diagram, corrective
  action plan, or describes a problem that has recurred despite previous fixes
  — even if they never say "RCA".
---

# Root Cause Analysis

Help the user find the *deepest actionable cause* of a problem — the factor that, if eliminated, prevents recurrence — rather than patching symptoms.

The single biggest hazard in RCA is **fluent causal storytelling**: a chain of causes that is coherent, mechanistic, actionable — and wrong, because it was built from plausibility instead of recorded evidence. A wrong RCA is worse than no RCA: it closes the investigation, gets written into documents as fact, and the problem returns wearing the same disguise. Everything in this process is designed to force evidence ahead of narrative.

The other classic failures: vague problem statements, stopping at a human error ("Bob made a mistake") instead of the system that allowed it, and corrective actions without owners or dates.

## Two modes of operation

Decide the mode from what the user gives you:

- **Facilitation mode** — the user has a problem but little structure. Walk them through the steps conversationally, one or two per exchange. Ask targeted questions; don't dump the whole framework at once.
- **Document mode** — the user supplies incident details (a timeline, logs, a description) and wants a finished analysis. Work through all steps yourself. Anything not supported by the provided record must be labeled an assumption or an unverified hypothesis — never silently promoted to fact.

In both modes the deliverable is the RCA report (template below). If the user wants Word or PDF output, use the corresponding docx/pdf skill for final rendering.

## The 7-step process

This extends the classic 6-step RCA with an explicit falsification step (step 5), because walking *toward* a cause is not the same as trying to *kill* it. Work in order; do not hunt root causes before evidence is gathered.

### 1. Define the problem

Write a problem statement a stranger could act on: **what** is happening (observable symptom, not presumed cause), **impact** (quantified — revenue, downtime, defect rate, customers), **scope** (what's affected and what is *not*), **timeframe** (onset, frequency, ongoing?).

Sharpen vague statements. "The website is slow" becomes "p95 checkout latency rose from 800ms to 4.2s between 14:00–16:30 UTC on July 12, EU customers only, ~340 abandoned carts." Test: if the problem statement contains "because", it's smuggling in a conclusion — strip it back to the symptom.

### 2. Gather recorded evidence

The rule with teeth: **if the system didn't record it, you don't know it.** Inferences from real symptoms feel like data — they are not. Two disciplines apply:

**Rank all evidence, and ban the bottom tiers as cause:**

1. **Exact records** — logs, database rows, captured payloads, timestamps, physical artifacts, measurements
2. **Rendered summaries** — dashboards, aggregated reports, monitoring graphs
3. **Narration** — a human's or an agent's *account* of what happened or what an error said
4. **Plausibility** — "that would explain it"

Tiers 3–4 may generate hypotheses; they may never support a causal claim. When someone reports "the file didn't exist", find the recorded error — the record may say something else entirely (e.g. a permission denial), and the difference is the whole diagnosis.

**Verify the operative target — and your verifier.** Confirm that the thing you're analyzing is the thing that actually ran: the deployed version, the actual config in effect, the machine/batch/shift in question. "It's deployed" is a hypothesis — verify by hash, version string, or direct inspection. Then verify the *substrate producing your evidence*: the test suite, the file transfer, the environment, the measurement device. A silently failed sync or a cached result hands you confident evidence about the wrong system, and every conclusion downstream inherits the error.

Build a timeline from tier 1–2 evidence. List what's missing. **Corollary:** when recorded state cannot answer the causal question, the RCA's first deliverable is *instrumentation* — logging, monitoring, measurement — not a cause. Say so plainly rather than filling the gap with story. And if the investigation reveals that the recorder shares the failure's blind spot (the instrument could not have seen this fault), the RCA is not done until the instrument can — fixing blind instrumentation is a corrective action of this RCA, not future work.

### 3. Identify causal factors

List every condition or event that contributed — not just the trigger. Most incidents need several things to go wrong at once; the trigger is merely the last domino. Mark each factor as a **direct cause** (in the causal chain) or **contributing condition** (made it possible or worse: missing alerting, no review step, staffing gap), and note which evidence tier supports it.

### 4. Determine the root cause

Select the approach by problem shape, and read the matching reference when you get here:

| Problem shape | Approach | Reference |
|---|---|---|
| Single deterministic defect in code/systems | Recorded-state replay → differential analysis → bisect → falsify | `references/code-systems.md` |
| Intermittent or rotating failures | Differential analysis; enumerate *distinct deterministic defects* before accepting "flaky" | `references/code-systems.md` |
| Organizational/process problem with interacting causes (staffing, suppliers, workflow, environment) | **Fishbone (Ishikawa) diagram** | `references/organizational.md` |
| Many problems or defect categories; must prioritize where to dig | **Pareto analysis**, then drill the top categories | `references/organizational.md` |

The hard gate, regardless of technique: **a cause may only be named from recorded state** (evidence tiers 1–2). For code/systems this means the fault reproduces RED through the real code path from exact recorded bytes before you name the cause. For organizational problems it means each fishbone branch or Pareto category is backed by records, not recollection.

**5 Whys** is a chaining method, not a starting point — use it to walk *downward* from an evidence-established cause toward the systemic root, never to construct the causal chain itself. It is the most seductive technique and the most dangerous: it rewards fluent causal storytelling, and a coherent, mechanistic, actionable chain can be completely wrong. Each "why" must cite recorded state, or it isn't a why — it's a guess with a number on it. A gated protocol and a worked counter-example (a plausible 5 Whys chain that was false end to end) are in `references/organizational.md`.

Stopping criterion: a root cause is (a) within someone's control to change, and (b) systemic — a process, design, or policy — not an individual's one-off action. "The engineer forgot" is never a root cause; "no checklist or automation covers this step" might be. If the chain exits the organization's control ("the vendor's data center flooded"), redirect to what is controllable: detection, redundancy, response. Multiple root causes are common — don't force one.

### 5. Attempt to falsify the root cause

You have a candidate cause. Now try to kill it before it goes in the report.

- **State the falsification condition:** "If X is the root cause, then we should observe Y / should NOT observe Z." Then go check the record or run the test.
- **Reproduce RED before naming the cause:** demonstrate the failure under the conditions the cause predicts. If you can't make it fail on demand, you don't yet understand it.
- **Prove GREEN after:** show the failure disappears when the cause is removed — and beware cached or stale results. One passing run proves nothing about an intermittent fault; match the observation window to the failure frequency. If failures rotate in character, suspect several deterministic defects rather than one flaky one.
- **Use controls where possible:** a positive control (known-bad case triggers detection) and negative control (known-good case doesn't) turn a story into a measurement.

In document mode, where you can't run experiments: state what would falsify the cause, check whether the provided record settles it, and if it doesn't, label the cause an **unverified hypothesis** in the report with the specific test that would confirm or kill it. That label is not a weakness of the report — it's the report's most valuable sentence.

### 6. Implement corrective actions

For each (surviving) root cause, propose actions at two levels: **immediate containment** (stops the bleeding — rollback, workaround; label it as containment, not the fix) and **systemic correction** (eliminates the root cause — process change, automation, design fix). Every action needs an **owner** (named person or role, not "the team") and a **target date**. An action without an owner is a wish. Trace each action back: would it have prevented *this* incident? If not, don't present it as a corrective action for this RCA.

### 7. Monitor and validate

Define how success will be verified: the metric, the threshold indicating recurrence, the monitoring period (long enough to cover the original failure frequency — a monthly failure needs more than two weeks of observation), and a scheduled follow-up to confirm actions were completed and effective. An RCA without a validation plan is a hypothesis, not a fix.

## Report structure

Use this template (adapt headings to the user's house style if they have one):

```markdown
# RCA: [short problem title]

**Date of analysis:** | **Author/participants:** | **Status:** Draft/Final

## 1. Problem statement
[What, impact, scope, timeframe — one tight paragraph]

## 2. Evidence & timeline
[Chronological table with timestamps; evidence sources with tier;
operative-target verification; noted gaps and any instrumentation needed]

## 3. Causal factors
[Direct causes and contributing conditions, each with its evidence tier]

## 4. Root cause analysis
[Technique used and why; the analysis itself (fishbone outline/diagram,
Pareto table, or evidence-gated 5 Whys chain); root cause(s) stated plainly]

## 5. Falsification check
[What would disprove each cause; what was tested or checked; verdict:
CONFIRMED / UNVERIFIED HYPOTHESIS (with the test that would settle it)]

## 6. Corrective actions
| # | Action | Type (containment/systemic) | Owner | Target date | Status |

## 7. Validation plan
[Metric, threshold, monitoring period, follow-up date]
```

For fishbone diagrams, render Mermaid or a structured outline (formats in `references/organizational.md`). For Pareto, include the frequency table with cumulative percentages.

## Tone and pitfalls

Keep the analysis **blameless**: name systems and processes, not people. Blame drives information underground and guarantees the next RCA has worse data.

Push back when the user stops early ("root cause: human error"), skips evidence ("we already know what happened"), asks you to bless a cause the record contradicts, or proposes fixes that don't trace to the identified cause. Do it directly — the value of the exercise is exactly in these moments.
