# RCA Techniques: Organizational and Multi-Incident Problems

Read this when the problem is organizational — process failures, quality trends, service degradation with human/process/supplier factors — or when many incidents/defect categories compete for attention. These techniques are non-linear by design: they force enumeration of competing causes instead of commitment to the first coherent chain.

## Contents
1. [Fishbone (Ishikawa) Diagram](#fishbone-ishikawa-diagram)
2. [Pareto Analysis](#pareto-analysis)
3. [Evidence-gated 5 Whys](#evidence-gated-5-whys)
4. [Combining techniques](#combining-techniques)

---

## Fishbone (Ishikawa) Diagram

**Best for:** problems where multiple independent causes converge, or where the team disagrees about the cause and needs to map the full space before drilling down.

**Mechanics:** The "head" is the problem statement. The "bones" are cause categories; brainstorm candidate causes into each, then mark each candidate with its evidence tier. Category sets by domain:

- **Manufacturing (6M):** Machine, Method, Material, Manpower (People), Measurement, Mother Nature (Environment)
- **Service/business (4S):** Surroundings, Suppliers, Systems, Skills
- **Software/ops:** People, Process, Technology, Environment, plus Monitoring/Detection as its own bone — detection failures are almost always part of the story

Categories are brainstorming prompts, not a taxonomy that matters in the final report. The value of the fishbone is the enumeration; the discipline is the evidence marking — a branch supported only by recollection or plausibility stays labeled SPECULATIVE and cannot be named a cause.

**Output formats:**

Structured outline (always works):

```markdown
**Problem:** Monthly invoice run produced 3% incorrect invoices in Q2.

- **Process**
  - Manual CSV export step between billing and ERP systems [TIER 1: export logs]
  - No reconciliation check after import [TIER 1: absence verified in pipeline config]
- **Technology**
  - Currency rounding differs between systems [TIER 1: reproduced with captured rows]
- **People**
  - Single person knows the export procedure; no backup [TIER 2: staffing records]
- **Environment**
  - Quarter-end volume spike doubles processing time [SPECULATIVE — pull job timings]
```

Mermaid rendering (when the environment renders Mermaid):

```mermaid
flowchart LR
    P[Process: manual CSV step,<br>no reconciliation] --> X((3% incorrect<br>invoices))
    T[Technology: rounding<br>mismatch] --> X
    H[People: single point<br>of knowledge] --> X
    E[Environment: quarter-end<br>volume spike?] --> X
```

After mapping, drill the evidenced branches on the critical path with evidence-gated 5 Whys (below) to reach the systemic root.

---

## Pareto Analysis

**Best for:** many problems or failure categories competing for attention; deciding *which* cause to dig into first. It prioritizes; it does not by itself find root causes.

**Mechanics:** Requires frequency or cost data per category — recorded counts, not impressions. Tally occurrences (or better, weight by impact/cost: 100 trivial errors can matter less than 3 catastrophic ones), sort descending, compute cumulative percentage. The categories covering ~80% of impact are the focus; run the appropriate root-cause technique on those. This directly counters "fix whatever came up this week" firefighting.

**Output format:**

```markdown
**Support tickets by cause, June (n=412):**

| Cause category | Count | % | Cumulative % |
|---|---|---|---|
| Password/login failures | 180 | 43.7% | 43.7% |
| Sync errors with mobile app | 122 | 29.6% | 73.3% |
| Billing questions | 48 | 11.7% | 85.0% |
| Feature confusion | 35 | 8.5% | 93.5% |
| Other | 27 | 6.5% | 100% |

**Focus:** login failures + sync errors = 73% of volume. RCA effort goes there.
```

If a chart helps, generate a Pareto chart (bars sorted descending + cumulative line) with matplotlib and embed it.

---

## Evidence-gated 5 Whys

**What it is:** a chaining method for walking *downward* from an evidence-established cause to the systemic root. **What it is not:** a way to construct the causal chain. Never start an RCA by asking "why" — start from recorded state, and only chain once each link is established.

The danger is worth restating: 5 Whys rewards fluent causal storytelling. A chain can be coherent, mechanistic, actionable, and completely wrong — and the true cause can live entirely outside the story's frame, where no amount of asking "why" will find it. See the worked counter-examples in `code-systems.md` §7.

**The gate:** every answer must cite recorded state (evidence tiers 1–2). An answer that cites narration or plausibility isn't a why — it's a guess with a number on it. If the evidence for a link doesn't exist, stop and collect it (or name instrumentation as the deliverable).

**Rules:**
- Test each link backwards: "[cause] happened, therefore [effect]" should sound necessary, not merely possible.
- If a "why" has two credible answers, the chain branches — track both, or widen to a fishbone.
- Five is a heuristic: stop at 3 if you've hit a systemic, controllable cause; continue past 5 if you haven't.
- Stop signs: blame ("Sam was careless" → reframe: "the process depends on one person never erring") or exiting the organization's control (redirect to detection/mitigation).

**Output format:**

```markdown
**Established by replay:** deploy at 14:10 introduced a query holding DB
connections 10x longer (reproduced from captured query + staging replay).

1. **Why did the query hold connections?** Missed index → full table scans.
   [TIER 1: EXPLAIN output on the captured query]
2. **Why was the index missing?** Schema change removing it shipped in a
   separate PR. [TIER 1: migration diff, PR #482]
3. **Why did that ship without catching it?** No performance review or
   automated check runs on schema changes. [TIER 1: CI config — no such gate]

**Root cause:** no performance gate on schema migrations. (Systemic, controllable.)
```

---

## Combining techniques

- **Pareto → drill:** many categories → prioritize → root-cause the top ones.
- **Fishbone → gated 5 Whys:** map the cause space → drill the evidenced branches.
- **Gated 5 Whys → Fishbone:** a "why" gets multiple credible answers → the chain isn't linear → widen out.
- **Any technique → falsification (step 5 of the process):** no cause goes in the report without its falsifiability statement.

State in the report which techniques were used and why — it lets reviewers judge whether the method fit the problem.
