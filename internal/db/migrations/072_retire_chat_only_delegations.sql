-- 072: Retire legacy chat-only orchestration tasks.
--
-- Operator data-contract: "if the only work product is a chat message, it is NOT
-- a task." Before this release the delegation path (internal/db
-- subagent_orchestration_repo.go CreateWorkflow) recorded a 'Delegated workflow'
-- task at delegation START for EVERY decomposition, then MarkCompleted'd it on
-- finish regardless of whether the delegated subtasks produced a real work
-- product or just a chat/text answer (a weather report, a person's bio, a
-- projects summary). Those completed chat-only rows are board pollution. The new
-- completion gate (delegationProducedWorkProduct) prevents future ones; this
-- migration heals existing instances (no hand-editing of production state).
--
-- Predicate (conservative — only clearly chat-only rows):
--   source  = 'orchestrate-subagents'   (delegation-originated tasks only)
--   status  = 'completed'               (a completed workflow has a known result;
--                                         pending/in_progress have not produced
--                                         output yet, so absence of evidence there
--                                         is meaningless — left untouched)
--   title   = 'Delegated workflow'      (the generic default title the chat-only
--                                         decomposition path minted; genuine work
--                                         delegations are spared by being either
--                                         non-completed or carrying delivery proof)
--   description NOT LIKE '%✓ delivered via %'  (defensive: never delete a row that
--                                         carries a work-output delivery proof)
--
-- Deletes the task row and its delegation outcomes; the task_events trail is
-- retained for RCA. Idempotent: re-running matches nothing once rows are gone.

DELETE FROM agent_delegation_outcomes
 WHERE parent_task_id IN (
   SELECT id FROM tasks
    WHERE source = 'orchestrate-subagents'
      AND status = 'completed'
      AND title = 'Delegated workflow'
      AND COALESCE(description, '') NOT LIKE '%✓ delivered via %'
 );

DELETE FROM tasks
 WHERE source = 'orchestrate-subagents'
   AND status = 'completed'
   AND title = 'Delegated workflow'
   AND COALESCE(description, '') NOT LIKE '%✓ delivered via %';
