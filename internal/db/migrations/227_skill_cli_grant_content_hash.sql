-- KOP-412: bind skill CLI grants to the approved skill content hash so editing
-- or replacing a skill's body invalidates prior binary grants.
ALTER TABLE skill_cli_grants ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
