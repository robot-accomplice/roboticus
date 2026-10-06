-- Structured summary fields for the Agent Task board cards.
--
-- The board previously showed a card's raw prompt (title) and raw result (description), which read
-- like the prompt rather than the work. These columns let the capture path attach a background-LLM
-- summary so a card surfaces, at a summary level: what the agent UNDERSTOOD it was asked to do, what
-- it did, the end product and where it can be found, and which agent performed the work.
--
-- `agent`   : the agent/subagent name that performed the work (structural, no LLM).
-- `summary` : a JSON object {"understood","done","product","location"} produced by the background
--             summary call. Nullable/empty for tasks captured before this migration or when the
--             summary call is unavailable; the UI falls back to title/description in that case.
ALTER TABLE tasks ADD COLUMN agent TEXT;
ALTER TABLE tasks ADD COLUMN summary TEXT;
