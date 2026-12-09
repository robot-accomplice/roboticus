# Decision records

Every major technology or architecture choice is made with a decision matrix (a bake-off), and the
whole record is kept here. A major choice is one that is costly to undo: a model, a library or
engine, a storage or search method, a protocol, a data format, or a module boundary.

## Rules

1. Name at least three candidates, and five or more when the choice allows it. Fewer than three is allowed only when no third real option exists; the record then says why. "Keep what we have" is a candidate when it is one.
2. Write the criteria and their weights before any candidate is scored.
3. Score each candidate from evidence: a measurement, a test run, or a cited source. Name the
   evidence for each score. A score with no evidence says "not measured".
4. Record the decision, the rationale, and why each other candidate lost.
5. Keep the record when the decision changes. Write a new record that supersedes it.
6. Add a short entry to `docs/architext/data/decisions.json` whose context names the record file.
   The architext entry is the summary; this file is the full record.

## File name

`YYYY-MM-DD-<short-slug>.md`, dated on the day of the decision.

## Template

```markdown
# <Decision title>

- Status: proposed | decided | superseded by <file>
- Date: YYYY-MM-DD
- Decided by: <role>
- Related: <plan, issue, PR>

## Question

<The branch point, in one or two sentences.>

## Candidates

| ID | Candidate | Summary |
|----|-----------|---------|
| C1 | ...       | ...     |

## Criteria and weights

Weights are set before scoring and sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| ...       | ...    | ...                |

## Matrix

Scores are 0 to 5. Weighted total = sum of (score x weight) / 5.

| Criterion | Weight | C1 | C2 | Evidence |
|-----------|--------|----|----|----------|
| ...       | ...    | .. | .. | ...      |
| **Total** | 100    | .. | .. |          |

## Decision

<The chosen candidate.>

## Rationale

<Why it won. Where the decision departs from the highest total, say why.>

## Rejected candidates

- C2: <why it lost>

## Consequences

<What changes, what must be measured after the change, and when to revisit.>
```
