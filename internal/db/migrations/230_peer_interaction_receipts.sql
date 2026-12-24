-- Auditable peer-agent interaction receipts binding admission, Agent Card
-- fingerprint, capability invoked, gate decision, message digest, and optional
-- x402 settlement reference into one record (KOP-171).
CREATE TABLE IF NOT EXISTS peer_interaction_receipts (
    id                      TEXT PRIMARY KEY,
    peer_handle             TEXT NOT NULL,
    agent_card_fingerprint  TEXT NOT NULL,
    capability              TEXT NOT NULL,
    gate_decision           TEXT NOT NULL,
    gate_reason             TEXT NOT NULL DEFAULT '',
    agency_decision_id      TEXT NOT NULL DEFAULT '',
    approval_request_id     TEXT NOT NULL DEFAULT '',
    message_digest          TEXT NOT NULL,
    settlement_ref          TEXT NOT NULL DEFAULT '',
    outcome                 TEXT NOT NULL,
    decided_by              TEXT NOT NULL DEFAULT '',
    issued_at               TEXT NOT NULL,
    expires_at              TEXT NOT NULL DEFAULT '',
    created_at              TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_peer_receipts_handle_created
    ON peer_interaction_receipts(peer_handle, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_peer_receipts_card_fp
    ON peer_interaction_receipts(agent_card_fingerprint);
CREATE INDEX IF NOT EXISTS idx_peer_receipts_settlement
    ON peer_interaction_receipts(settlement_ref)
    WHERE settlement_ref != '';
CREATE INDEX IF NOT EXISTS idx_peer_receipts_outcome
    ON peer_interaction_receipts(outcome, created_at DESC);
