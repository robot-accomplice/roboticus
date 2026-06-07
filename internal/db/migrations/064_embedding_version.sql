-- Track the embedding scheme (model + task-prefix scheme + ollama runtime
-- version) that produced each stored vector. A prefix-scheme or runtime change
-- yields a new fingerprint so old vectors are recognized as stale and re-embedded
-- instead of silently mixing incompatible vectors.
--
-- Context (2026-06-06 RCA): an ollama runtime auto-update (0.24.0 -> 0.30.6)
-- shifted nomic-embed-text output; combined with prefix-less, out-of-distribution
-- embedding it broke a calibrated guard floor. Versioning makes such drift
-- recoverable (stale vectors re-embed) instead of silent.
ALTER TABLE embeddings ADD COLUMN embedding_version TEXT NOT NULL DEFAULT '';
ALTER TABLE tool_embeddings ADD COLUMN embedding_version TEXT NOT NULL DEFAULT '';
