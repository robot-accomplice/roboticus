-- Record transparent, auditable request and response payloads and direction
-- on every peer_interaction_receipt so all agent-to-agent communication is
-- inspectable after the fact and remains auditable.
ALTER TABLE peer_interaction_receipts ADD COLUMN direction TEXT NOT NULL DEFAULT 'inbound';
ALTER TABLE peer_interaction_receipts ADD COLUMN request_payload TEXT NOT NULL DEFAULT '';
ALTER TABLE peer_interaction_receipts ADD COLUMN response_payload TEXT NOT NULL DEFAULT '';
