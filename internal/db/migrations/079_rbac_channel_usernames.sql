-- RBAC v1.4.0 slice 3: a passive per-channel username directory so an operator can
-- onboard by @handle (/grant assistant @alice) instead of a raw numeric sender_id.
-- Telegram's Bot API cannot resolve an arbitrary @username to a user id (privacy):
-- a bot only learns the (username, sender_id) pair by SEEING that user's messages.
-- The daemon records the last-seen mapping here on inbound, and /grant resolves the
-- @handle against it. This is a directory, NOT an authority record — the audited
-- authority tables (rbac_users / rbac_identity_bindings / rbac_role_assignments) are
-- unchanged and remain the source of truth for who holds what role.
CREATE TABLE IF NOT EXISTS rbac_channel_usernames (
    channel    TEXT NOT NULL,          -- platform, e.g. "telegram"
    username   TEXT NOT NULL,          -- lowercased @handle WITHOUT the leading '@'
    sender_id  TEXT NOT NULL,          -- the numeric channel sender id last seen for this handle
    updated_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (channel, username)
);
