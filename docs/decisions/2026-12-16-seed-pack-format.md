# Seed pack format: plain-text format for expert knowledge packs (Decision E)

- Status: decided 2026-12-16 (C2: Structured YAML)
- Date: 2026-12-16
- Decided by: principal / engineering (Dreaming Plan Phase 2.5, Scenario S3)
- Related: `docs/design/dreaming-plan.md` (Phase 2 item 5, Scenario S3, Decision E)

## Question

A human domain expert or operator must be able to author, diff, validate, lend, and withdraw a
reusable knowledge pack (typed facts, lessons, procedures, and verification questions) without
writing code. Which on-disk pack format should Roboticus adopt?

## Candidates

| ID | Candidate | Summary |
|----|-----------|---------|
| C1 | Markdown with YAML front matter | Metadata in `---` front matter; facts, lessons, procedures, and questions parsed from Markdown headings/bullets. |
| C2 | Structured YAML (`.yaml`) | Explicit typed lists (`facts`, `lessons`, `procedures`, `questions`) with comments (`#`), multi-line prose blocks (`\|`), and line-numbered validation via `gopkg.in/yaml.v3`. |
| C3 | TOML (`.toml`) | Matches `config.toml` (`go-toml/v2`), using `[[facts]]`, `[[lessons]]`, `[[procedures]]`, `[[questions]]` array-of-tables syntax. |
| C4 | JSON (`.json`) | Strict machine-oriented object format with no comments and mandatory escaping for multi-line prose. |
| C5 | Guided interview generator | Interactive CLI/UI questionnaire that prompts an expert and emits a pack file. Complementary authoring UX, not an independent on-disk format. |

## Criteria and weights

Weights are set before scoring and sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Non-programmer readability & authoring | 30 | Clarity of a 10-entry pack (facts + lessons + procedures + questions) for a domain expert in any plain-text editor. |
| Actionable validation errors | 25 | Ability to pinpoint exact entry/field and line/key when a required field or trust value is missing or malformed. |
| Diff & review quality | 20 | Line-oriented readability in `git diff` and PR review when a single fact or lesson changes. |
| Exact typed mapping | 20 | Deterministic, unambiguous mapping to `semantic_memory`, `lesson_memory`, `procedural_memory`, and S3 recall questions without fragile prose heuristics. |
| Implementation & dependency cost | 5 | Reuse of existing `go.mod` parsers (`gopkg.in/yaml.v3`, `go-toml/v2`, `encoding/json`) without adding new dependencies. |

## Matrix

Scores are 0 to 5. Weighted total = sum of (score x weight) / 5.

| Criterion | Weight | C1 | C2 | C3 | C4 | C5 | Evidence |
|-----------|--------|----|----|----|----|----|----------|
| Non-programmer readability & authoring | 30 | 4 | 5 | 3 | 1 | 5 | C2 allows comments, bare strings, and `\|` multi-line text without `[[table]]` brackets (C3) or JSON quote/comma errors (C4). C1 is readable for prose but awkward when each lesson needs 4 structured fields (`situation`, `mistake`, `lesson`, `quote`). |
| Actionable validation errors | 25 | 2 | 5 | 4 | 4 | 4 | `yaml.v3` exposes line numbers on decode errors and exact field/entry index validation; Markdown heading/bullet parsers (C1) silently mis-parse freeform formatting. |
| Diff & review quality | 20 | 4 | 5 | 4 | 2 | n/m | C2/C3 produce clean line-level diffs per entry; C4 suffers trailing-comma churn; C5 must emit one of C1–C4. |
| Exact typed mapping | 20 | 2 | 5 | 5 | 5 | 5 | C2/C3/C4 map 1:1 to typed Go structs for facts, lessons, procedures, and recall questions; C1 requires brittle Markdown conventions. |
| Implementation & dependency cost | 5 | 3 | 5 | 5 | 5 | 2 | `gopkg.in/yaml.v3` and `go-toml/v2` are already direct dependencies in `go.mod`; C1 needs custom Markdown section parsing; C5 requires a full interactive flow on top of a file format. |
| **Total** | 100 | 64 | 100 | 81 | 57 | n/m | Total = sum of weight x score / 5. |

## Decision

**C2 (Structured YAML, `.yaml`)** is the seed pack format.

## Rationale

1. Every seed pack carries four distinct typed sections (`facts`, `lessons`, `procedures`, `questions`) plus provenance metadata (`id`, `version`, `author`, `trust`). Structured YAML maps directly to those types with zero custom prose parsing while remaining natural to read and comment for non-programmers.
2. `gopkg.in/yaml.v3` is already a direct dependency in `go.mod`, so `roboticus seed check` produces clear, actionable validation messages with zero new dependencies.
3. C5 (guided interview) is not rejected as a future authoring aid: once the C2 schema is stable, an interview wizard can emit C2 `.yaml` packs directly.

## Rejected candidates

- **C1 (Markdown + front matter):** Good for freeform notes, but brittle when representing multi-field lessons (`situation`, `mistake`, `lesson`) and procedures with deterministic validation.
- **C3 (TOML):** Strong typed mapping, but repeated `[[facts]]` / `[[lessons]]` headers and triple-quoted strings are noisier than YAML for human-authored knowledge packs.
- **C4 (JSON):** No comments, fragile comma/quote syntax, and poor ergonomics for non-programmers.
- **C5 (Guided interview):** Authoring UX rather than a storage format; depends on choosing C2 first.

## Consequences

- `roboticus seed check <file>` validates the YAML schema and prints what each entry becomes.
- `roboticus seed lend <file>` previews additions, pack-version updates, and locally superseded skips before writing anything.
- `roboticus seed withdraw <pack-id>` retires pack-owned rows without touching locally learned or locally superseded memory, keeping the loan audit record in `seed_pack_loans`.
