-- A subagent may carry an allow-list of tool names (KOP-325). When set, that subagent can use only
-- those tools; every other call is refused before it runs.
--
-- The column is a JSON array of tool names. NULL means the list is UNSET: the subagent keeps every
-- tool, exactly as before. An empty array '[]' means the list is SET and empty: the subagent can use
-- no tool at all. The two are different on purpose, so do not fold NULL into '[]'. Every subagent that
-- existed before this column keeps its current behaviour.
ALTER TABLE sub_agents ADD COLUMN allowed_tools_json TEXT;
