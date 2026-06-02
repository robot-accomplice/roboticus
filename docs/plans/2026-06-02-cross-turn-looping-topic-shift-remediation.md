# Remediation: cross-turn navigation looping + topic-shift over-persistence

Status: **IMPLEMENTED 2026-06-02** (commits `33050c22` Defect A, `c079da0e`
Defect B). Operator approved the fix direction ("that + topic-shift
displacement") on 2026-06-02 and the conservative-embedder-gate option for B.

## Implementation notes (what changed vs. this diagnosis)

- **Defect A — implemented as diagnosed, with one correction.** A 404 is
  returned by the fetch tool as a *successful* `*Result` whose body carries the
  `HTTP 404` status line (only DNS/SSRF/network errors land with status
  `error`). So failures are classified from the **output**, not the status
  column (`agenttools.IsPermanentWebFailure`), and the restore query scans
  recent web-read calls regardless of status. Permanent (404/403/410/DNS/SSRF)
  is counted; transient (timeout/5xx/429) and unclassifiable errors are never
  blocked. `pipeline.restoreRecentFailedSources` (mirrors
  `restoreRecentInspectionRoot`) seeds the session; the loop folds the count
  into its `failCount>=2` suppression; a `## Previously Failed Sources` prompt
  hint informs the model. URL fingerprint normalized via
  `agenttools.WebSourceFingerprint`.
- **Defect B — framing sharpened.** Substantive (long) topic-shift messages
  already pass through `ContextualizeShortFollowup` **unchanged** — there is no
  code path that steers them toward the pending action, so the observed
  MeteoSwiss "didn't pivot" was Defect A, not B. The genuine B path is a
  **short** topic-divergent message misclassified as a continuation. Fixed with
  an embedder margin-based gate (`GuardSemanticClassifier.PendingActionTopicDiverges`)
  that protects generic confirmations via an affirmation centroid and only
  displaces on a confident topic shift; fails safe to resume on any error.
- **Open / deferred:** the Defect B real-embedder soak
  (`TestPendingActionTopicDivergenceSoak`, build tag `soak`) could not run in
  the implementation environment (local ollama 0.30.0 missing the llama-server
  binary). Thresholds are reasoned defaults (= `CompletionAssertionThreshold`);
  **run the soak on a healthy embedder host to calibrate.** Live MeteoSwiss
  re-run on `~/.roboticus-dev` remains for the operator manual-exercise.

---

Original diagnosis (retained for reference):

Surfaced during the live Telegram manual-exercise (agent Duncan, session
8faa17de, MeteoSwiss-weather/Dubai-trip context). Duncan kept re-trying a
non-existent `meteoswiss.../meyrin.html` (the real page is zipcode-based,
`.../meyrin/1217.html`) and did not pivot when the operator changed topic to
flight-prep + an 11:30 meeting.

## Confirmed architecture (verified against current code)

- **The ReAct `Loop` is ephemeral per message.** `executorAdapter.RunLoop`
  (`internal/daemon/daemon_adapters.go:1048`) builds a fresh `agent.NewLoop`
  every turn, so loop-detection state (`failedCalls`, `recentCalls` on the
  `Loop` struct) **resets each turn**. Cross-turn repeats are structurally
  invisible to it.
- **The `Session` is DB-rehydrated per turn, window-bounded.**
  `Pipeline.loadSession` (`internal/pipeline/pipeline_stages.go:1189`) creates a
  fresh `NewSession` and reloads only the **last 50** `session_messages`.
- **`loadSession` restores only `user`/`assistant`/`system` roles — never
  `tool`** (switch at `pipeline_stages.go:1220-1231`). So across turns the model
  loses **all** prior tool results, including failed-navigation outputs.
- **`tool_calls` DOES durably persist every execution cross-turn** —
  `tool_name`, `input` (args/URL), `output`, `status` (`internal/db/schema.go:80`,
  insert `internal/db/tools_repo.go:36`). Failed web calls land with status
  `error` / `blocked` / `suppressed` / `blocked_duplicate_source_read`
  (`internal/agent/loop.go:1849,1869,1962,2050`). This data is **unbounded by the
  50-message window** and is **already read at turn start** for filesystem
  inspection by `restoreRecentInspectionRoot` (`pipeline_stages.go:1237`) — a
  proven hook to mirror.
- **Loop dedup keys on exact `tool + ":" + arguments`** (`loop.go:1808`,
  `failCount >= 2` suppress at `loop.go:1810`); `detectLoop` only fires when the
  whole recent-call window is byte-identical (`loop.go:3177`). Trivial URL
  variations (trailing slash, fragment) evade both.
- **Pending action is re-derived each turn from `LastAssistantContent()`**
  (`internal/session/session.go:150` → `DetectPendingActionArtifact`). The
  in-memory `ContinuationArtifact` is lost on DB-rehydration. There is no
  mechanism to clear/supersede the pending action when the user introduces a
  clearly different new task, so a stale "navigate MeteoSwiss" proposal keeps
  getting re-derived and steering the agent.

## Defect A — cross-turn failed-navigation amnesia (the looping)

Root cause = three compounding gaps: (1) ephemeral per-turn loop state; (2)
tool results not rehydrated cross-turn (model amnesia) + the persisted
`tool_calls` failures never consulted for navigation avoidance; (3) exact-param
keying that variations evade; and the model never learns the correct URL
pattern from a 404.

### Remediation
1. **Read persisted failures at turn start** (mirror
   `restoreRecentInspectionRoot`): query `tool_calls` for recent **permanently**
   failed web-nav/web-read executions (web tools; status in a permanent-failure
   set — see open question on transient vs permanent) grouped by
   `(tool_name, normalized input URL)` with counts.
2. **Seed the Loop's `failedCalls`** from those counts so a URL that already
   failed ≥2× in prior turns trips the existing `failCount >= 2` suppression
   immediately. Thread the counts via `loadSession` onto the `Session`, then have
   the Loop read them at construction (or pass through `LoopDeps`).
3. **Surface a proactive "previously-failed sources — do not re-attempt: [URLs]"
   hint** into the turn context so the MODEL adapts, not just the dedup
   (addresses the URL-pattern-learning gap; the suppression message only fires
   after a wasted attempt).
4. **Normalize the web-nav fingerprint** (strip trailing slash/fragment, lowercase
   host) so near-identical URLs collapse to one key for dedup.

### Open design questions (decide next session)
- **Transient vs permanent failure.** Only suppress on permanent failures
  (404/not-found/blocked/policy), NOT transient (timeout/5xx/network) — a
  transient failure may succeed on retry. Relates to
  `[[project_per_model_timeouts]]`. Classify by status + output markers.
- **Window/TTL.** Bound the cross-turn memory (recent N turns or time window) so a
  URL isn't blocked forever.
- **Threading site.** `loadSession`-sets-on-Session vs query-in-`RunLoop`-into-`LoopDeps`.

## Defect B — topic-shift over-persistence

Root cause = the pending action is re-derived from `LastAssistantContent()` every
turn with no displacement when the user starts a clearly different task.
`ContextualizeShortFollowup` only handles SHORT followups, so the substantive
flight-prep message took a different path that still resumed the weather task.

### Remediation
1. When the new user message is a substantive new task whose **topic diverges**
   from the pending action's subject, suppress the pending-action/continuation
   steering for that turn (and clear the stale pending action).
2. **Topic-divergence detection via the embedder** (semantic), NOT lexical —
   compare the new user message against the pending action subject; displace when
   divergence exceeds a threshold. Reuse `SemanticClassifier`/embedder per
   `[[project_semantic_classifier]]`; a lexical heuristic would violate
   systemic-over-adhoc (`[[feedback_no_bandaids]]`).

### Open investigation (do first, next session)
- **Locate where the pending action steers a SUBSTANTIVE (non-short) new-topic
  turn.** `ContextualizeShortFollowup` (heuristics.go) only handles short
  followups; the flight-prep message's continuation came from elsewhere — likely
  the loop's continuation/TOTOF artifact or the pending action injected into the
  prompt regardless of the new message. Trace that injection point before
  implementing B.

## Test strategy (TDD, next session)
- A: unit — seeding `failedCalls` from a `tool_calls`-derived count suppresses the
  3rd attempt; normalized fingerprint collapses `?#`/trailing-slash variants;
  transient failures are NOT suppressed. Integration — two-turn pipeline where a
  URL 404s turn 1 and is suppressed/avoided turn 2. Live — re-run the MeteoSwiss
  loop on ~/.roboticus-dev.
- B: unit — a topic-divergent new task clears/suppresses the pending action;
  a genuine continuation still resumes. Live — "Welcome back" resumes-offer
  (already fixed); a new substantive topic displaces the stale task.
