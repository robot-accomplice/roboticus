# Agent Task Tracking Board — Spec

Date: 2026-06-09 · Status: build-ready

> **Scope note:** This is a planning/spec document (future work), not current
> architecture. It is persisted here per the operator's request; build is not yet
> authorized. Symbol/field names marked "verify" must be confirmed against the
> live code before implementation.

## Goal
A single board showing what the agent is actually working on — both the durable
tasks it already holds (cron/bounty/revenue/agency-discovered) and new work-output
tasks it produces in conversation — without conflating the two, with the ability to
hide aged-out completed items.

## Locked decisions
- Backfill existing durable tasks AND track new conversational work-output tasks.
- Durable items surfaced as a SEPARATE swimlane / source filter (never conflated).
- Reuse the existing `tasks` table; swimlanes derive from `source`.
- Capture only multi-step deliverables (not Q&A), post-turn, off the trajectory.
- Reuse existing task statuses as board columns.
- User can filter out completed tasks by age (hide, not delete).

## 1. Data model
Reuse `tasks` (`id, title, description, status, priority, source, created_at, updated_at`).
- Swimlane derived from `source`: `work_output` → "Agent Work" lane; all else → "Durable".
- New work-output tasks: `source = 'work_output'`.
- Add nullable column `origin_session_id TEXT` (small migration) — traceability + dedup
  for work-output tasks; durable tasks leave it null.

## 2. Capture (new work-output tasks)
- Trigger: post-turn, async, off the trajectory (not per-message).
- Criterion (multi-step deliverable, not Q&A): create only when the completed turn shows
  real work — any of: ≥1 state-changing tool/action executed; executive plan with
  ≥2 subgoals; an artifact produced. Skip pure conversational answers, greetings,
  acknowledgements, single trivial lookups, and shortcut/cache-served turns.
- Write: title = concise deliverable summary; description = details/outcome;
  status = `done` if finished in-turn else `in_progress`/`pending`; priority = default;
  source='work_output'; origin_session_id = the session.
- Dedup/continuation: if an open work_output task already exists for the same
  origin_session_id thread, UPDATE it instead of minting a duplicate.

## 3. Lifecycle
Reuse statuses as columns: `pending → in_progress → done` (+ `failed`/`cancelled`/
`dismissed` terminal), shared by both lanes.

## 4. Board surface (WS-first)
- Subscribe to a `tasks.board` topic; server pushes on any `tasks` change (no polling).
- Layout: lanes (Agent Work | Durable) × columns (status).
- Filters:
  - Source filter — multi-select of `source` (isolate cron/bounty/revenue/agency within Durable).
  - Completed-age filter — "Hide completed tasks older than N days." Applies ONLY to
    terminal statuses (done/completed/cancelled/failed/dismissed): shown only when
    `updated_at > now − N days`. Non-terminal always shown. Options: 1d/7d/30d/all,
    default 7d. View filter (hide), never delete.

## 5. API / WS contract
- `tasks.board.snapshot` payload:
  `{ lanes:[{key,label,columns:[{status,tasks:[...]}]}], sources:[...distinct],
     filters:{ source[], completed_max_age_days } }`
- Filters applied server-side (SQL), echoed back so the UI reflects active filters.

## 6. Non-goals
- No change to task execution / agency / scheduling — this only surfaces state.
- Not a general PM tool.

## 7. Capture hook — placement & shape
Hook at end of the turn pipeline in `internal/pipeline/pipeline_run_stages.go`, after
`Outcome` is finalized and trajectory/diagnostics recorded; dispatch
`maybeCaptureWorkOutputTask(ctx, pc)` onto the existing post-turn background worker
(off the response path). Skip when the turn was served by a shortcut or the response
cache.

Signals (verify exact field/table names):
- state-changing tool executions ≥ 1 (`Outcome.tool_calls` / `react_traces`, exclude read-only)
- executive plan `subgoal_count ≥ 2`
- artifact produced (`exercise_results.artifact_evidence_json` non-empty / file-write action)
Gate = (toolActions ≥ 1 OR subgoalCount ≥ 2 OR artifactProduced) AND NOT servedByShortcutOrCache.

    func (p *Pipeline) maybeCaptureWorkOutputTask(ctx, pc) {
      if pc.servedByShortcut || pc.servedByCache { return }
      sig := summarizeTrajectorySignals(pc)
      if !sig.isMultiStepDeliverable() { return }
      title, desc := deriveDeliverable(pc, sig)   // reuse existing turn summary if present; no LLM call on hot path
      sessionID := pc.session.ID()
      // dedup: one open work_output task per session-thread
      SELECT id FROM tasks WHERE source='work_output' AND origin_session_id=?
        AND status IN ('pending','in_progress') ORDER BY updated_at DESC LIMIT 1
      status := "in_progress"; if sig.completedInTurn { status = "done" }
      if existing { UPDATE tasks SET title,description,status,updated_at WHERE id=existing }
      else { INSERT INTO tasks (id,title,description,status,priority,source='work_output',
             origin_session_id,created_at,updated_at) }
      p.bus.NotifyTopicChanged(TopicTaskBoard)   // live WS push
    }

deriveDeliverable: prefer an existing post-turn summary/trajectory title; only fall back
to lightweight summarization if none — no LLM call on the hot path.

WS wiring: add `TopicTaskBoard` + a `tasks.board.snapshot` handler running the §4/§5
grouped query honoring source + completed-age filters server-side; NotifyTopicChanged
on any tasks mutation (capture, agency status, manual cancels).

Symbols to verify before building: post-turn dispatch point + background-worker handle
in pipeline_run_stages.go; `pc.servedByShortcut`/`servedByCache` flags (add where the
shortcut/cache short-circuit returns if absent); trajectory signal sources; EventBus
`NotifyTopicChanged`; `db.NewID()`.

## 8. Tests (acceptance)
1. Capture fires for a multi-step deliverable turn; NOT for trivial Q&A/greeting/shortcut/cache.
2. Continuation updates (not duplicates) for the same origin_session_id.
3. Backfill: durable tasks render in Durable lane, grouped by status; source filter isolates a sub-source.
4. Age filter: a `done` task updated 10 days ago is hidden at 7d, shown at "all"; a `pending` task always shown.
5. Swimlane separation: work_output never in Durable and vice-versa.
