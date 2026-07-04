-- RBAC v1.4.0 (F18): in-chat, authority-gated group onboarding. Replaces the
-- hand-edited channels.telegram.allowed_chat_ids for GROUP admission — an operator types
-- /admit inside a group and the daemon, after an AuthorityOperator check, records the
-- group here, so the channel gate admits it LIVE (no config edit, no restart). This is an
-- ADMISSION record ("the bot may operate in this chat"), NOT an authority record ("who
-- holds what role"); the audited rbac_users / rbac_identity_bindings /
-- rbac_role_assignments tables remain the source of truth for roles.
CREATE TABLE IF NOT EXISTS rbac_admitted_chats (
    channel     TEXT NOT NULL,          -- platform, e.g. "telegram"
    chat_id     TEXT NOT NULL,          -- the channel chat/group id admitted
    admitted_by TEXT NOT NULL,          -- operator sender id who admitted it (audit trail)
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (channel, chat_id)
);
