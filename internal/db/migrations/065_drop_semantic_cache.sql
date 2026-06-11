-- Remove the semantic response cache (v1.1.1).
--
-- Context (2026-06-11 incident): the content-keyed response cache replayed a
-- stale, context-bound directive as the answer to a conversational greeting,
-- contaminating session state and cascading into an unwanted filesystem
-- inspection delivered as a raw listing. Production data showed the cache was
-- harmful and valueless: zero entries stored since 2026-04-16 (store-side
-- guards had already strangled it), tokens_saved = 0 lifetime, and the entire
-- replayed-hit population was context-dependent or stale-fact answers (a
-- wrong clock reading served 11 times). Behavioral soaks always wiped this
-- table, so the certified agent behavior is the cache-off behavior. Answer
-- replay is architecturally at odds with an agent whose responses depend on
-- live state; provider-side prompt caching supplies the legitimate savings.
DROP INDEX IF EXISTS idx_cache_hash;
DROP TABLE IF EXISTS semantic_cache;
