-- A structured skill's tool chain is a second tool-execution sink beside the agent Loop (KOP-200).
-- Each chain step now writes a tool_calls row, so the ledger must say which chain run a row belongs
-- to and where in that run it fell.
--
-- chain_id groups the steps of ONE run of a chain. Two runs of the same skill in one turn get two
-- ids, so their rows stay separable. chain_step is the 1-based position of the step in the chain.
--
-- NULL in both columns means the row did not come from a skill chain. Every row that existed before
-- these columns reads that way, which is what it was.
ALTER TABLE tool_calls ADD COLUMN chain_id TEXT;
ALTER TABLE tool_calls ADD COLUMN chain_step INTEGER;
