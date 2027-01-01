# S3 (Seed Packs) and Phase 3 (Inspiration Reflection) Evaluation

Status: measured 2026-12-17.

## 1. Scenario S3: Seed Pack Recall Curve

Harness: `internal/agent/memory/s3_seed_eval_test.go` (build tag `s3eval`).
Pack: 8 typed facts, 2 lessons, 2 procedures, and 12 expert recall questions (2,048-token budget).

| Arm | Store | Pack Questions | Avg Band Tokens | Live Plain Recall | Notes |
|---|---|---:|---:|---:|---|
| Unseeded | Fresh store | 0 / 12 | 65 | — | Baseline |
| Seeded (v1) | Fresh store | 12 / 12 | 363 | — | 8/8 facts, 2/2 lessons, 2/2 procedures |
| Local override + v2 lend | Fresh store | `skip_local_wins=1` | — | — | Local override retrieved (`8.5% contingency`), v2 did not overwrite |
| After `withdraw` | Fresh store | 0 / 12 | — | — | 11 pack rows withdrawn; local override still retrieved |
| Unseeded | Live store copy (117 MB) | 0 / 12 | — | 16 / 18 | Baseline personal recall |
| Seeded (v1) | Live store copy (117 MB) | 12 / 12 | 658 | 16 / 18 | Zero regression on personal recall |

### Defects caught and fixed during S3 measurement

1. **Seeded procedures were invisible to retrieval (`0/2` -> `2/2`):** `procedural_memory` rows written by `LendSeedPack` had `success_count = 0, failure_count = 0`, and `retrieval_tiers_procedural.go` only emitted tool counters (skipping `total == 0`) and never read `procedural_memory.steps`. Added `writeProceduralNamedSteps` gated on `db.ContentTerms(query)` (no browse fallback, honoring F7).
2. **Pre-218 database upgrade crash:** `schema_ddl_agency_bounds.go` ran `CREATE INDEX IF NOT EXISTS idx_agency_decisions_confirmation` during `initSchema()` before migration `218_agency_confirmations.sql` added the `confirmation` column, causing `db.Open()` to fail on existing live databases. Removed the premature index from baseline DDL (migration 218 creates it) and added `TestOpen_UpgradesPre218AgencyDecisionsWithoutConfirmationColumn`.

## 2. Phase 3: Inspiration Reflection on Live Store Copy

Harness: `internal/agent/memory/p3_inspiration_eval_test.go` (build tag `p3eval`), run against the local chat model (`127.0.0.1:8091`, `qwen3-30b-a3b`, temperature 0, `enable_thinking=false`) on a backup copy of the live store.

| Pass | Duration | Ideas Written | Grounded Evidence Rate | Feedback Loop Result |
|---|---:|---:|---:|---|
| Pass 1 (baseline) | 20,695 ms (20.7s) | 3 | 3 / 3 (100% valid refs) | Proposed grounded ideas citing `episodic_memory`, `working_memory`, and `semantic_memory`. |
| Pass 2 (after rejecting `"Verify Email Integration Status"`) | 21,465 ms (21.5s) | 3 | 3 / 3 (100% valid refs) | Did not repeat the rejected email idea; pivoted to `"Verify Airport Transfer Timing"`. |

### Findings from Phase 3 measurement

1. **Reworded duplicate pending ideas (fixed):** `inspirationDedupHash` previously hashed `title + "\n" + nextStep`, so Pass 2 re-inserted pending ideas with identical titles (`"Confirm Dietary and Activity Constraints"`, `"Clarify HTTP 401 vs 403"`) when the model slightly reworded `next_step`. Fixed by hashing normalized `title` only.
2. **Stale `working_memory` open loops:** Some generated ideas came from older `working_memory` items (e.g. a past flight reminder or already-answered question). Keeping `working_memory` open loops pruned on answer/expiry is a separate follow-up to improve signal-to-noise before enabling autonomous outreach.

## Reproduce

```bash
# S3 seed pack eval (no model needed)
ROBOTICUS_S3_STORE=/tmp/store-copy.db ROBOTICUS_S3_PLAIN_CASES=~/.roboticus/eval/recall-cases.json \
  go test -v -tags s3eval -run TestS3SeedPackEval -count=1 ./internal/agent/memory/

# Phase 3 inspiration eval (against local chat model)
ROBOTICUS_P3_STORE=/tmp/store-copy.db ROBOTICUS_P3_ENDPOINT=http://127.0.0.1:8091/v1/chat/completions \
  go test -v -tags p3eval -run TestP3InspirationEval -count=1 ./internal/agent/memory/
```
