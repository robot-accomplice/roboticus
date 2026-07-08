-- Rule-14 latency instrumentation: surface per-turn inference timing so a slow-turn
-- RCA is answerable from recorded state instead of a bespoke details_json query.
--
-- The per-attempt facts already live in turn_diagnostic_events (model_attempt_finished
-- carries latency_ms / tokens_in / tokens_out), but the turn-level KV-cache-miss
-- fingerprint — an uncached tool-schema prefix RE-EVALUATED on every inference call
-- (multiple attempts, each large prompt_tokens + high latency) — is invisible until
-- those slices are summed. These columns hold that sum: total inference wall-time,
-- the worst single attempt (the re-prefill cost), and prompt/decode token totals.
-- A cache MISS reads as high total_inference_ms with prompt_tokens_total ~=
-- attempts * prefix_size; a HIT collapses total_inference_ms toward decode-only.
--
-- Additive, backfilled to 0 for existing rows (historical turns simply lack the
-- breakdown); NOT NULL DEFAULT 0 matches the base schema in schema_ddl.go.

ALTER TABLE turn_diagnostics ADD COLUMN total_inference_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turn_diagnostics ADD COLUMN max_attempt_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turn_diagnostics ADD COLUMN prompt_tokens_total INTEGER NOT NULL DEFAULT 0;
ALTER TABLE turn_diagnostics ADD COLUMN decode_tokens_total INTEGER NOT NULL DEFAULT 0;
