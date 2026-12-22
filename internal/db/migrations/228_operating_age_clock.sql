-- KOP-198: Stamp episodic and semantic memories with cumulative operating time
-- (in seconds) at write/update so relevance decay and dormancy pruning measure
-- lived operating hours rather than calendar wall-clock time spent powered off.
-- Existing rows stay NULL and fall back to wall-clock created_at/updated_at.
ALTER TABLE episodic_memory ADD COLUMN operating_age_sec REAL;
ALTER TABLE semantic_memory ADD COLUMN operating_age_sec REAL;
