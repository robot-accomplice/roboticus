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
- Capture only turns that produced/required a work product beyond a message to the
  operator (an artifact written, a state change, an outbound third-party send) — not
  Q&A or read-only lookups reported back. Post-turn, off the trajectory. The bar is the
  OUTPUT, not step-count or effort.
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
- Criterion — **did the turn produce/require a work product beyond a message to the
  operator?** (the bar is the OUTPUT, not the effort). The operator-facing reply is the
  baseline and is never itself a work product. Capture only when the turn produced or
  required something that exists/acts beyond that reply — an artifact (file/document
  written), a state change (cron job created/triggered/deleted, task created, config
  changed, funds moved), or an outbound action to a third party (an email/message sent
  to someone other than the operator). Don't read "work product" pedantically: a
  read-only lookup whose result is simply reported back to the operator is just a
  message to the operator, not a work product — even if it used tools or took many
  internal steps. "Multi-step deliverable" was the wrong axis; complexity/step-count
  is irrelevant.
  - Concretely, reuse the `agenttools.OperationClass` taxonomy: capture when the turn
    executed (or was obligated to execute) at least one **work-product** operation —
    `artifact_write`, `authority_write`, `scheduling` (create/run/delete), `execution`,
    `data_write`, memory-write, `delegation`, an outbound third-party send, or a
    financial action. Do NOT capture read-only classes — `inspection`, `web_read`,
    `data_read`, `runtime_context_read`, `artifact_read`, `task_inspection` — those only
    produce the operator-facing reply.
  - Skip greetings, acknowledgements, and shortcut/cache-served turns regardless.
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

Gate — **did this turn execute a work-product operation?** Walk the turn's executed
tool calls and map each to its `agenttools.OperationClass` (the same taxonomy the
tool-grounding classifier and the action-evidence machinery already use). Capture iff
at least one executed op is a work-product class (artifact_write, authority_write,
scheduling create/run/delete, execution, data_write, memory-write, delegation, outbound
third-party send, financial action) — NOT a read-only class. Read-only tool use that
only feeds the operator reply does not qualify.

    Gate = (≥1 executed tool op is a work-product OperationClass)
           AND NOT servedByShortcutOrCache.

This deliberately does NOT depend on step-count, subgoal-count, or response length —
those were the wrong axis. It reuses `OperationClassForName` (read vs write/action),
so there is one taxonomy, not a parallel heuristic.

    func (p *Pipeline) maybeCaptureWorkOutputTask(ctx, pc) {
      if pc.servedByShortcut || pc.servedByCache { return }
      if !producedWorkProduct(pc) { return }   // any executed tool op in a work-product OperationClass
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
1. Capture fires when the turn executed a work-product op (e.g. cron created, file
   written, funds moved); NOT for a read-only lookup reported back, greeting, shortcut, or cache —
   even a many-step lookup that only produces the operator-facing reply must NOT fire.
2. Continuation updates (not duplicates) for the same origin_session_id.
3. Backfill: durable tasks render in Durable lane, grouped by status; source filter isolates a sub-source.
4. Age filter: a `done` task updated 10 days ago is hidden at 7d, shown at "all"; a `pending` task always shown.
5. Swimlane separation: work_output never in Durable and vice-versa.
