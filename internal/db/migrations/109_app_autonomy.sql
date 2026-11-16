-- Autonomy mode per (app, action), its change history, a shadow log and outcome counts (KOP-292, PM Phase 0 E5).
-- The engine stores and counts. The operator decides. The engine never changes a mode by itself and
-- ships no threshold defaults.
--
-- WHY THE MODE IS PER ACTION. One app does many acts, and their risk differs. Sending a status
-- summary is not closing a risk. A single mode per app would force the riskiest act to set the pace
-- for all of them. A new action has no row and reads as 'propose', so reading a mode writes nothing
-- and an unseen action always asks first.
--
-- WHY HISTORY AND REASON ARE MANDATORY. A mode is a grant of authority. Whoever graduates or
-- revokes it must be named, and must say why, or nobody can later answer "who let this run
-- unattended". changed_by and reason are NOT NULL, and the repository refuses empty values. A change
-- to the same mode still writes a row: the operator asserted it.
--
-- WHY COUNTS ARE ROWS WITH AN EPOCH. PM-R32 says a revocation resets the mode AND the qualifying
-- counts. Nothing here deletes a row. A reset increments count_epoch on the autonomy row, and
-- counting filters on the current epoch. The superseded outcomes stay readable for root-cause work.
--
-- shadow_log keeps what an app WOULD have done in shadow mode, so a named auditor can read it
-- before graduation (PM-R70). intended is JSON, enforced here.
CREATE TABLE IF NOT EXISTS app_action_autonomy (
    app_id      TEXT NOT NULL,
    action      TEXT NOT NULL,
    mode        TEXT NOT NULL CHECK(mode IN ('propose','shadow','auto')),
    count_epoch INTEGER NOT NULL DEFAULT 0,
    updated_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_by  TEXT,
    PRIMARY KEY (app_id, action)
);
CREATE TABLE IF NOT EXISTS app_action_autonomy_history (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    old_mode   TEXT NOT NULL,
    new_mode   TEXT NOT NULL,
    changed_by TEXT NOT NULL,
    reason     TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_autonomy_history_action ON app_action_autonomy_history(app_id, action, created_at);
CREATE TABLE IF NOT EXISTS app_action_shadow_log (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    intended   TEXT NOT NULL CHECK(json_valid(intended)),
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_shadow_log_action ON app_action_shadow_log(app_id, action, created_at);
CREATE TABLE IF NOT EXISTS app_action_outcomes (
    id         TEXT PRIMARY KEY,
    app_id     TEXT NOT NULL,
    action     TEXT NOT NULL,
    mode       TEXT NOT NULL,
    outcome    TEXT NOT NULL CHECK(outcome IN ('approved','rejected','overridden')),
    epoch      INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_app_action_outcomes_count ON app_action_outcomes(app_id, action, epoch, mode, outcome);
