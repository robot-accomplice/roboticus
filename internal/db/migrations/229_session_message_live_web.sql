-- Persist the turn classifier's live-web verdict per user message (KOP-467 / KOP-428 option B).
-- NULL = legacy or unclassified message (caller falls back to the bounded classifier walk);
-- 0 = classified as not live-web; 1 = classified as live-web.
ALTER TABLE session_messages ADD COLUMN leans_live_web INTEGER;
