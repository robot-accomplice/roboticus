-- v1.2.0: indexes for per-turn hot-path scans found by the resource-efficiency
-- audit. Each matches a real query that runs every turn:
--
--   * model_selection_events: the in-session model-shift lookup
--     (SELECT selected_model ... WHERE session_id = ? ORDER BY created_at DESC)
--     scanned the table per turn with only a turn_id/created_at index — no
--     covering (session_id, created_at) index existed.
--   * episodic_memory: lifecycle/recall reads filter by memory_state and order
--     by recency.
--   * semantic_memory: state/category reads order by recency.
--
-- All are additive CREATE INDEX IF NOT EXISTS — safe to re-run.
CREATE INDEX IF NOT EXISTS idx_model_selection_events_session_created
    ON model_selection_events (session_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_episodic_memory_state_created
    ON episodic_memory (memory_state, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_semantic_memory_state_category_updated
    ON semantic_memory (memory_state, category, updated_at DESC);
