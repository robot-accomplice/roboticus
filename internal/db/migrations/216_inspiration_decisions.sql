-- Dreaming Phase 3 item 7: the principal's decision on an idea feeds the next reflection pass.
--
-- WHY. A rejected idea must lower the weight of its pattern. The reflection pass reads the
-- recently decided ideas with their outcome and the principal's reason, so the reason must be
-- stored on the idea. agency_decisions keeps the audit row; this column is the reflection input.
ALTER TABLE inspiration_ideas ADD COLUMN decision_reason TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_inspiration_ideas_decided ON inspiration_ideas(status, updated_at);
