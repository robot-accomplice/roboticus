-- Memory earns its place by CONTACT (recall / reinforcement), not creation age. last_contacted_at
-- is bumped whenever a memory is recalled or reinforced (MemoryRepository.MarkContacted); the
-- cold-demotion (repairColdMemory) demotes ACTIVE memory not contacted within the cold window, so
-- un-recalled memory ages out to make space while recalled/reinforced memory keeps its place.
--
-- Backfilled to created_at for existing rows so nothing is treated as instantly cold. New rows are
-- left NULL until their first contact; every reader uses COALESCE(last_contacted_at, created_at),
-- so a never-contacted memory's effective last-contact is its creation time, giving it the full
-- cold window before demotion. SQLite forbids a non-constant default on ADD COLUMN, which is why
-- the column is nullable + COALESCE rather than DEFAULT (datetime('now')).
ALTER TABLE episodic_memory ADD COLUMN last_contacted_at TEXT;
ALTER TABLE semantic_memory ADD COLUMN last_contacted_at TEXT;

UPDATE episodic_memory SET last_contacted_at = created_at WHERE last_contacted_at IS NULL;
UPDATE semantic_memory SET last_contacted_at = created_at WHERE last_contacted_at IS NULL;

-- Indexes for the cold-demotion sweep (WHERE memory_state = 'active' AND last_contacted_at < cutoff).
CREATE INDEX IF NOT EXISTS idx_episodic_last_contacted ON episodic_memory(memory_state, last_contacted_at);
CREATE INDEX IF NOT EXISTS idx_semantic_last_contacted ON semantic_memory(memory_state, last_contacted_at);
