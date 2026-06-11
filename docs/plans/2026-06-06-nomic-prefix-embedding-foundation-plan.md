# nomic task-prefix embedding foundation — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.
>
> **EPHEMERAL scratch — DO NOT COMMIT this plan or the design doc.** Durable record goes to `docs/architext/data/` (decision + rule) in the final task.

**Goal:** Embed nomic-embed-text in-distribution with its required task prefixes, version-tag + re-embed persisted vectors, pin/assert the ollama runtime, and recalibrate every guard/classifier floor against that pinned, prefixed baseline — eliminating the runtime-drift regression class that turned `TestPendingActionTopicDivergenceSoak` red.

**Architecture:** A task-typed embedding API applies the correct nomic prefix at the single lowest point (`embedOpenAI`). An `embedding_version` fingerprint (model+prefix-scheme+runtime) marks stored vectors; stale ones re-embed via existing backfill/hash-key machinery. The runtime version is pinned in config and asserted by the embedder-check gate + startup. Every absolute floor is empirically re-derived against the pinned, prefixed baseline.

**Tech Stack:** Go, SQLite, ollama (nomic-embed-text v1.5), the in-repo `internal/llm` embedder + `internal/pipeline` guards.

**Design spec:** `docs/plans/2026-06-06-nomic-prefix-embedding-foundation-design.md`

**Branch:** `c/v1.1.0-program` (stay).

**Calibration invariant for ALL recalibration tasks:** ollama must be the pinned version (0.30.6) and reachable; `nomic-embed-text` installed. Floor values below are **empirically derived during the task** (run harness → observe distribution → set with documented safety gap); they are NOT guessable in advance. Never set a floor by "nudging until green" — set it from the observed affirmation/shift (or in-category/neutral) clusters with an explicit gap, and document the runtime+prefix it was derived against.

---

## File Structure

- `internal/llm/embedding.go` (MODIFY) — `EmbedTask` type + constants; `Embed`/`EmbedSingle` gain a `task` param; `embedOpenAI` prepends the prefix; `embeddingVersionFingerprint()`.
- `internal/llm/embedding_task.go` (NEW) — `EmbedTask` constants + `taskPrefix(EmbedTask) string` + `EmbeddingPrefixSchemeID` const (bump to invalidate). Keeps `embedding.go` focused.
- Call sites (MODIFY, declare task): `internal/pipeline/semantic_classifier.go`, `internal/pipeline/pending_action_divergence.go`, `internal/pipeline/post_turn.go`, `internal/llm/classifier.go`, `internal/agent/ingest.go`, `internal/agent/tools/prune.go`, `internal/agent/tools/registry.go`, `internal/agent/memory/retrieval.go`, `internal/agent/memory/manager_classify.go`, `internal/agent/memory/consolidation_phases.go`, `internal/agent/memory/manager.go`.
- `internal/db/migrations/0NN_embedding_version.sql` (NEW) — add `embedding_version TEXT` to `embeddings` and `tool_embeddings`.
- `internal/llm/cache.go` (MODIFY) — semantic-cache prompt embedding uses `TaskClustering`; embedding stored/compared under the version.
- Re-embed staleness: `internal/agent/tools/registry.go` (tool_embeddings version check) + `internal/agent/memory/consolidation_phases.go` (`phaseEmbeddingBackfill` stale-version check).
- Runtime assert: `internal/llm/embedder_resolve.go` or new `internal/llm/embedder_runtime.go` (NEW) — probe `/api/version`; `internal/core/config.go` (expected version field); `cmd/models/embedder_check.go` (assert); daemon startup (assert, warn-not-fatal).
- Floors (MODIFY during recalibration): `internal/pipeline/pending_action_divergence.go`, `internal/pipeline/semantic_classifier.go`, `internal/llm/classifier.go`, `internal/agent/memory/manager_classify.go`.

---

## Task 1: `EmbedTask` type + prefix application

**Files:**
- Create: `internal/llm/embedding_task.go`
- Modify: `internal/llm/embedding.go` (`embedOpenAI` request build)
- Test: `internal/llm/embedding_task_test.go` (new)

- [ ] **Step 1: Write the failing test**

Create `internal/llm/embedding_task_test.go`:

```go
package llm

import "testing"

func TestTaskPrefix_NomicTasks(t *testing.T) {
	cases := map[EmbedTask]string{
		TaskSearchQuery:    "search_query: ",
		TaskSearchDocument: "search_document: ",
		TaskClassification: "classification: ",
		TaskClustering:     "clustering: ",
	}
	for task, want := range cases {
		if got := taskPrefix(task); got != want {
			t.Fatalf("taskPrefix(%v) = %q, want %q", task, got, want)
		}
	}
}

func TestApplyTaskPrefix_PrependsPerText(t *testing.T) {
	out := applyTaskPrefix(TaskSearchQuery, []string{"seat preference", "weather"})
	if out[0] != "search_query: seat preference" || out[1] != "search_query: weather" {
		t.Fatalf("unexpected prefixed texts: %#v", out)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/llm/ -run 'TestTaskPrefix_NomicTasks|TestApplyTaskPrefix_PrependsPerText' -v`
Expected: FAIL — undefined `EmbedTask`, `taskPrefix`, `applyTaskPrefix`.

- [ ] **Step 3: Create `embedding_task.go`**

```go
package llm

import "strings"

// EmbeddingPrefixSchemeID identifies the current task-prefix scheme. Bump it to
// invalidate every persisted vector when the prefix mapping changes.
const EmbeddingPrefixSchemeID = "nomic-task-v1"

// EmbedTask selects the nomic-embed-text task-instruction prefix. nomic v1.5 is
// trained to require these; embedding raw text is out-of-distribution and yields
// fragile, runtime-sensitive cosine margins.
type EmbedTask int

const (
	// TaskClustering — symmetric similarity / dedup / divergence (default).
	TaskClustering EmbedTask = iota
	// TaskSearchQuery — the query side of asymmetric retrieval.
	TaskSearchQuery
	// TaskSearchDocument — the document side of asymmetric retrieval.
	TaskSearchDocument
	// TaskClassification — category assignment.
	TaskClassification
)

func taskPrefix(t EmbedTask) string {
	switch t {
	case TaskSearchQuery:
		return "search_query: "
	case TaskSearchDocument:
		return "search_document: "
	case TaskClassification:
		return "classification: "
	default:
		return "clustering: "
	}
}

func applyTaskPrefix(t EmbedTask, texts []string) []string {
	p := taskPrefix(t)
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = p + s
	}
	return out
}
```

- [ ] **Step 4: Apply the prefix in `embedOpenAI`**

In `internal/llm/embedding.go`, change `embedOpenAI` to accept the task and prefix the inputs. Replace the `body` construction (currently `"input": texts`):

```go
func (ec *EmbeddingClient) embedOpenAI(ctx context.Context, p *Provider, texts []string, task EmbedTask) ([][]float32, error) {
	body := map[string]any{
		"input": applyTaskPrefix(task, texts),
		"model": p.EmbeddingModel,
	}
	// ... unchanged from here ...
```

(Threading the `task` param into `Embed`/`embedOpenAI` happens in Task 2; for now add the param and pass `TaskClustering` from the single current caller `Embed` to keep the package compiling.)

- [ ] **Step 5: Run to verify pass + package builds**

Run: `go test ./internal/llm/ -run 'TestTaskPrefix_NomicTasks|TestApplyTaskPrefix_PrependsPerText' -v && go build ./internal/llm/`
Expected: PASS / build OK.

- [ ] **Step 6: Commit**

```bash
git add internal/llm/embedding_task.go internal/llm/embedding_task_test.go internal/llm/embedding.go
git commit -m "feat(embed): nomic task-prefix scheme applied at the embed request seam"
```

---

## Task 2: Thread `task` through `Embed`/`EmbedSingle` + declare task at every call site

**Files:**
- Modify: `internal/llm/embedding.go` (`Embed`, `EmbedSingle` signatures + `fallbackNgram` unchanged/task-ignored)
- Modify all 11 call-site files per the mapping table.
- Test: `internal/llm/embedding_test.go` (existing — update calls)

- [ ] **Step 1: Change the public signatures**

In `embedding.go`:

```go
func (ec *EmbeddingClient) Embed(ctx context.Context, texts []string, task EmbedTask) ([][]float32, error) {
	// ... switch unchanged except: return ec.embedOpenAI(ctx, p, texts, task)
	// FormatGoogle path: embedGoogle ignores task (Google models don't use nomic prefixes) — leave as-is.
}

func (ec *EmbeddingClient) EmbedSingle(ctx context.Context, text string, task EmbedTask) ([]float32, error) {
	results, err := ec.Embed(ctx, []string{text}, task)
	// ... unchanged
}
```

The n-gram `fallbackNgram(texts)` ignores `task` (hashing raw text is fine; the prefix only matters for the semantic provider).

- [ ] **Step 2: Update every call site to declare its task**

Apply the mapping (compile-driven — the build names each unconverted caller):

| File:line (approx) | Call | task |
|---|---|---|
| `pipeline/pending_action_divergence.go:93,97` + `ensureCentroids` anchor embeds | message, subject, neutral/affirmation anchors | `llm.TaskClustering` |
| `pipeline/semantic_classifier.go:262,296` (+ centroid builds) | response, phrase anchors | `llm.TaskClassification` |
| `pipeline/post_turn.go:158` | memory chunk (document) | `llm.TaskSearchDocument` |
| `llm/classifier.go:166` | text vs labels | `TaskClassification` |
| `agent/ingest.go:270` | ingested chunk (document) | `llm.TaskSearchDocument` |
| `agent/tools/prune.go:84` | tool-search query | `llm.TaskSearchQuery` |
| `agent/tools/registry.go:123` | tool descriptors (documents) | `llm.TaskSearchDocument` |
| `agent/memory/retrieval.go:245` | retrieval query | `llm.TaskSearchQuery` |
| `agent/memory/manager_classify.go:26,36` | query + prototypes | `llm.TaskClassification` |
| `agent/memory/consolidation_phases.go:54,441,465` | stored content (54), dedup pair (441,465) | 54 → `TaskSearchDocument`; 441,465 → `TaskClustering` |
| `agent/memory/manager.go:102` | stored content (document) | `llm.TaskSearchDocument` |

> Both sides of a symmetric comparison MUST share a task. In
> `semantic_classifier.go` the response AND the centroid phrase anchors use
> `TaskClassification`. In `pending_action_divergence.go` the message, subject,
> and both centroids use `TaskClustering`. In `manager_classify.go` the query and
> prototypes use `TaskClassification`.

- [ ] **Step 3: Update existing tests that call Embed/EmbedSingle**

`grep -rn "EmbedSingle(\|\.Embed(" internal --include='*_test.go'` and add the task arg (use `llm.TaskClustering` unless the test asserts a retrieval/classification behavior).

- [ ] **Step 4: Build + vet the whole tree**

Run: `go build ./... && go vet ./...`
Expected: OK (fix any remaining unconverted caller the compiler names).

- [ ] **Step 5: Commit**

```bash
git add -A
git commit -m "refactor(embed): declare an EmbedTask at every embedding call site"
```

---

## Task 3: `embedding_version` fingerprint + schema

**Files:**
- Create: `internal/db/migrations/0NN_embedding_version.sql` (use the next free migration number)
- Modify: `internal/llm/embedding.go` (add `EmbeddingVersion()` / `embeddingVersionFingerprint`)
- Test: `internal/llm/embedding_test.go`, `internal/agent/memory/architecture_test.go`

- [ ] **Step 1: Write the migration**

Create `internal/db/migrations/0NN_embedding_version.sql` (replace `0NN` with the next number after the highest existing migration):

```sql
-- Track the embedding scheme (model + prefix-scheme + runtime) that produced
-- each stored vector, so a prefix/runtime change marks old vectors stale and
-- triggers re-embedding instead of silently mixing incompatible vectors.
ALTER TABLE embeddings ADD COLUMN embedding_version TEXT NOT NULL DEFAULT '';
ALTER TABLE tool_embeddings ADD COLUMN embedding_version TEXT NOT NULL DEFAULT '';
```

- [ ] **Step 2: Write the fingerprint + failing test**

Add to `internal/llm/embedding_test.go`:

```go
func TestEmbeddingVersion_IncludesModelSchemeRuntime(t *testing.T) {
	v := embeddingVersionFingerprint("nomic-embed-text", "0.30.6")
	if !strings.Contains(v, "nomic-embed-text") || !strings.Contains(v, EmbeddingPrefixSchemeID) || !strings.Contains(v, "0.30.6") {
		t.Fatalf("fingerprint missing a component: %q", v)
	}
}
```

Add to `embedding.go`:

```go
// embeddingVersionFingerprint identifies the scheme that produced a vector.
// Any change (model, prefix scheme, runtime) yields a new fingerprint so stored
// vectors are recognized as stale and re-embedded.
func embeddingVersionFingerprint(model, runtimeVersion string) string {
	return model + "|" + EmbeddingPrefixSchemeID + "|" + runtimeVersion
}

// EmbeddingVersion returns the current fingerprint for the active provider.
func (ec *EmbeddingClient) EmbeddingVersion(runtimeVersion string) string {
	p := ec.provider.Load()
	model := "ngram"
	if p != nil && p.EmbeddingModel != "" {
		model = p.EmbeddingModel
	}
	return embeddingVersionFingerprint(model, runtimeVersion)
}
```

- [ ] **Step 3: Run tests + migration applies**

Run: `go test ./internal/llm/ -run TestEmbeddingVersion_IncludesModelSchemeRuntime -v && go test ./internal/agent/memory/ -run TestArchitecture -v`
Expected: PASS (the memory architecture test opens a TempStore which applies all migrations).

- [ ] **Step 4: Commit**

```bash
git add internal/db/migrations/ internal/llm/embedding.go internal/llm/embedding_test.go
git commit -m "feat(embed): embedding_version fingerprint (model+scheme+runtime) + schema columns"
```

---

## Task 4: Runtime version probe + pin + assert

**Files:**
- Create: `internal/llm/embedder_runtime.go`
- Modify: `internal/core/config.go` (expected runtime version field), `cmd/models/embedder_check.go` (assert)
- Test: `internal/llm/embedder_runtime_test.go` (new)

- [ ] **Step 1: Failing test for the version parser**

Create `internal/llm/embedder_runtime_test.go`:

```go
package llm

import "testing"

func TestParseOllamaVersion_FromAPI(t *testing.T) {
	v, err := parseOllamaVersionJSON([]byte(`{"version":"0.30.6"}`))
	if err != nil || v != "0.30.6" {
		t.Fatalf("got %q err=%v, want 0.30.6", v, err)
	}
}
```

- [ ] **Step 2: Implement the probe**

Create `internal/llm/embedder_runtime.go`:

```go
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ProbeOllamaVersion queries the ollama /api/version endpoint. baseURL is the
// provider URL (e.g. http://127.0.0.1:11434).
func ProbeOllamaVersion(ctx context.Context, baseURL string) (string, error) {
	url := strings.TrimRight(baseURL, "/") + "/api/version"
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama /api/version returned %d", resp.StatusCode)
	}
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 256)
	for {
		n, rerr := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if rerr != nil {
			break
		}
	}
	return parseOllamaVersionJSON(buf)
}

func parseOllamaVersionJSON(b []byte) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	if v.Version == "" {
		return "", fmt.Errorf("no version in response")
	}
	return v.Version, nil
}
```

- [ ] **Step 3: Add the config field**

In `internal/core/config.go`, add to the embedder/provider config struct:

```go
// ExpectedEmbedderRuntime pins the embedder runtime version the behavioral
// floors were calibrated against. The embedder-check gate and startup fail/warn
// loud on mismatch so runtime drift surfaces immediately (see RCA: ollama
// 0.24->0.30 silently shifted nomic margins past the calibrated floors).
ExpectedEmbedderRuntime string `json:"expected_embedder_runtime,omitempty" toml:"expected_embedder_runtime" mapstructure:"expected_embedder_runtime"`
```

Set the default to `"0.30.6"` in `config_defaults.go` (the pinned calibration runtime).

- [ ] **Step 4: Assert in the embedder-check gate**

In `cmd/models/embedder_check.go`, after the existing semantic-tier success branch, probe and compare:

```go
if tier.Mode == llm.EmbedModeProvider {
	_ = printBenchmarkField(os.Stdout, "Embedder", fmt.Sprintf("semantic (%s / %s)", tier.Provider, tier.Model))
	if want := strings.TrimSpace(cfg.<EmbedderProvider>.ExpectedEmbedderRuntime); want != "" {
		got, perr := llm.ProbeOllamaVersion(cmd.Context(), tier.URL) // tier exposes the provider URL
		if perr != nil {
			return fmt.Errorf("release gate FAIL: cannot probe embedder runtime version: %w", perr)
		}
		_ = printBenchmarkField(os.Stdout, "Runtime", got)
		if got != want {
			return fmt.Errorf("release gate FAIL: embedder runtime %s != pinned %s — floors were calibrated against %s; recalibrate or pin the runtime", got, want, want)
		}
	}
	_ = printBenchmarkField(os.Stdout, "Gate", "PASS")
	return nil
}
```

(If `tier` does not already expose the URL, thread it from `BuildEmbedder`.)

- [ ] **Step 5: Build + test**

Run: `go test ./internal/llm/ -run TestParseOllamaVersion_FromAPI -v && go build ./...`
Expected: PASS / build OK.

- [ ] **Step 6: Commit**

```bash
git add internal/llm/embedder_runtime.go internal/llm/embedder_runtime_test.go internal/core/config.go internal/core/config_defaults.go cmd/models/embedder_check.go
git commit -m "feat(embed): probe + pin + assert the ollama runtime version (drift fails loud)"
```

---

## Task 5: Re-embed stale vectors (version-gated)

**Files:**
- Modify: `internal/agent/tools/registry.go` (tool_embeddings staleness), `internal/agent/memory/consolidation_phases.go` (`phaseEmbeddingBackfill` staleness), `internal/llm/cache.go` (cache stores/compares under version)
- Test: `internal/agent/tools/registry_test.go`, `internal/agent/memory/consolidation_test.go`

- [ ] **Step 1: Failing test — stale tool embedding is re-embedded**

In `internal/agent/tools/registry_test.go`, seed a `tool_embeddings` row with a stale `embedding_version` and assert the registry treats it as a miss (re-embeds). (Match the existing tool-embedding test pattern in that file; assert the row's `embedding_version` equals the current fingerprint after a lookup.)

- [ ] **Step 2: Gate tool_embeddings on version**

In `registry.go` where tool embeddings are read/written, add `embedding_version` to the write and require it to equal the current fingerprint in the read/staleness check (alongside the existing `description_hash`). On mismatch → re-embed + update the row with the new version.

- [ ] **Step 3: Failing test — stale memory vector backfilled**

In `internal/agent/memory/consolidation_test.go`, seed an `embeddings` row with an empty/old `embedding_version` and assert `phaseEmbeddingBackfill` re-embeds it (version updated, blob replaced).

- [ ] **Step 4: Gate memory backfill on version**

In `consolidation_phases.go` `phaseEmbeddingBackfill`, treat rows whose `embedding_version` != current fingerprint as needing (re)embedding; write the fingerprint on insert/update.

- [ ] **Step 5: Cache under version**

In `cache.go`, the semantic-cache prompt embedding path uses `TaskClustering` and stores/compares only vectors whose version matches current (else ignore → recompute). Simplest: include the fingerprint in the embedding cache row and skip non-matching rows on read.

- [ ] **Step 6: Run + build**

Run: `go test ./internal/agent/tools/ ./internal/agent/memory/ ./internal/llm/ -count=1 && go build ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add -A
git commit -m "feat(embed): version-gate stored vectors; stale tool/memory/cache vectors re-embed"
```

---

## Task 6+: Recalibrate each guard/classifier (one task per floor)

> **Empirical procedure (apply per guard). Pinned ollama 0.30.6 + nomic-embed-text must be running.** This is NOT a guessable code edit.

For each guard below, as its own task + commit:

- [ ] **Step 1: Observe** — run the guard's soak/observation harness against the real embedder and capture the per-case margins (the soaks already print them, e.g. `affMargin`/`relMargin`):
  `OLLAMA_URL=http://127.0.0.1:11434 EMBED_MODEL=nomic-embed-text go test -tags soak -run <SoakTest> ./internal/pipeline/ -count=1 -v`
- [ ] **Step 2: Derive** — from the printed clusters (e.g. affirmations vs shifts; in-category vs neutral), choose the floor at the midpoint of the gap, then back it off toward the safe side by a documented margin. Record the observed cluster bounds in the constant's comment (replace the stale `(observed affirmations >= -0.008, observed shifts <= -0.031)` note).
- [ ] **Step 3: Set + document** — update the constant with the derived value and a comment citing the runtime (`0.30.6`), the prefix scheme (`nomic-task-v1`), and the observed bounds.
- [ ] **Step 4: Verify** — re-run the soak; it must pass with NO case inside the safety gap. If clusters overlap (no separating value exists), STOP and escalate (this means the prefixed embedder genuinely cannot separate the corpus — a design decision, not a calibration).
- [ ] **Step 5: Commit** — `git commit -m "calibrate(<guard>): floor against pinned ollama 0.30.6 + nomic-task-v1"`

Guards/floors to recalibrate (each its own task):
- **Task 6:** `PendingActionAffirmationFloor` + `PendingActionDivergenceMargin` (`pending_action_divergence.go`) — soak `TestPendingActionTopicDivergenceSoak`. **This is the release-blocking one.**
- **Task 7:** `semantic_classifier.go` 5 category `Threshold`s + `CompletionAssertionThreshold` — soak `TestGuardEmbedderSoak` / `TestGuardSemanticBenignNoFalsePositive` (and any classifier unit tests asserting category hits).
- **Task 8:** `internal/agent/memory/manager_classify.go` `threshold = 0.3` — its classification test/soak.
- **Task 9:** `internal/llm/classifier.go` per-set thresholds — its tests.
- **Task 10:** `TestFinancialGuardGroundingGate` margin (if it carries a tunable floor) — verify still green; recalibrate only if red.

> After each recalibration, also run the non-soak unit tests for that package to catch any test that hardcoded an expectation tied to the old margins.

---

## Task 11: Full verification + durable record

**Files:** `docs/architext/data/decisions.json`, `docs/architext/data/rules.json`, `docs/architext/data/releases/v1-1-0.json` (+ `index.json`)

- [ ] **Step 1: All embedder soaks green**

Run: `OLLAMA_URL=http://127.0.0.1:11434 EMBED_MODEL=nomic-embed-text bash scripts/run-embedder-soak.sh`
Expected: `EMBEDDER SOAK: PASS` (all 4, including `TestPendingActionTopicDivergenceSoak`).

- [ ] **Step 2: Full release-gate sweep on HEAD**

Run, in order, expecting all green:
```bash
gofmt -l . ; git diff --check ; go vet ./...
golangci-lint run ./...
govulncheck ./...
go test -race -timeout 30m ./...
go test ./... -run TestArchitecture -count=1
go test -v -run TestLiveSmokeTest -timeout 120s .
bash scripts/run-soak-fuzz.sh
go run . models embedder-check   # now also asserts runtime == pinned 0.30.6
architext validate
```

- [ ] **Step 2b: Flat .md docs (continuity + GitHub presentation)**

Architext is the machine source of truth, but the human-readable flat docs must
also reflect reality. Update:
- `docs/memory-architecture-spec.md` — add the embedder section: nomic task
  prefixes per consumer, the `embedding_version` fingerprint, runtime pin/assert,
  and that floors are calibrated against the pinned runtime.
- `docs/architecture-rules-diagrams.md` — note the embedder-runtime-pinned
  invariant where the embedding/guard flow is described.
- `docs/regression-test-matrix.md` — add/adjust rows for the prefix scheme,
  version-gated re-embed, runtime assert gate, and the recalibrated floors.
- `CHANGELOG.md` `[Unreleased]` — add Changed/Fixed entries for the prefix
  foundation + runtime pin + recalibration (fixes the runtime-drift regression).
- `docs/contributing.md` / embedder-foundation notes — document
  `roboticus models provision-embedder` + the pinned runtime expectation for
  anyone running the embedder soaks locally.

- [ ] **Step 3: Architext durable record**

Add decision `embedding-task-prefix-foundation` (problem = ollama 0.24->0.30 nomic drift past prefix-less absolute floors; decision = task prefixes + version fingerprint + runtime pin/assert + recalibration; consequences = floors are runtime-tied, drift now fails loud, relative-decision redesign deferred) to `decisions.json`. Add rule (Architecture, high) `embedder-runtime-pinned-invariant`: the embedder runtime version is a pinned, asserted invariant; behavioral floors are calibrated against it and must be re-derived if it changes. Run `architext validate`.

- [ ] **Step 4: Release Truth**

Add a completed item `embedding-prefix-runtime-calibration` under `agency-autonomy` (depends on `memory-grounding-loop-robustness`); refresh `final-release-gates` evidence with the green sweep on the new HEAD; refresh `index.json` counts (run `architext validate`, which enforces the generated summary).

- [ ] **Step 5: Commit bookkeeping**

```bash
git add docs/architext/data/
git commit -m "docs(architext): record embedding task-prefix foundation + runtime-pinned invariant + Release Truth"
```

---

## Out of scope (separate future items)

- Relative/anchor-based guard decisions (drift-robust floors).
- Bundling/vendoring the ollama runtime.
- FP1 / 2b memory items.
