-- KOP-295: record provider prompt-cache creation and read tokens separately on inference_costs.
ALTER TABLE inference_costs ADD COLUMN cache_creation_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inference_costs ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0;
