-- Retire the legacy per-turn delegation_outcomes table (migration 015 era).
-- It was a write-only dead path: the pipeline recorded a per-turn outcome with a
-- quality_score, but the only reader was GET /api/delegations, which no client ever
-- called. Real delegations are recorded per-subagent in agent_delegation_outcomes
-- (the orchestrator path), which is what the Observability delegation view and its
-- WS topic render. Dropping the table; indexes drop with it.
DROP TABLE IF EXISTS delegation_outcomes;
