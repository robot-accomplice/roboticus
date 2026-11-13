-- Audit trail for app-declared required settings (KOP-288).
--
-- An app manifest declares settings the operator must supply (see appstate.Manifest.Settings). Every
-- value set goes through configstate.SetPersonaSetting, which writes the value and one row here in ONE
-- transaction, so a value never changes without evidence of who changed it, when, and through which
-- surface.
--
-- VALUE IS NULL-ABLE. A secret never reaches the database: its value lives in the keystore and this
-- row records only that a set happened. value_redacted = 1 marks those rows, so a reader can tell
-- "secret, value withheld" from "no value recorded".
--
-- ACTOR AND SOURCE ARE NOT NULL. An audit row without them cannot answer "who" or "through what".
-- source is free text (cli_setup, cli_config, dashboard_ws); the engine attaches no meaning to it.
CREATE TABLE IF NOT EXISTS setting_audit (
    id             TEXT PRIMARY KEY,
    key            TEXT NOT NULL,
    value          TEXT,
    value_redacted INTEGER NOT NULL DEFAULT 0,
    actor          TEXT NOT NULL,
    source         TEXT NOT NULL,
    set_at         TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_setting_audit_key ON setting_audit(key, set_at);
