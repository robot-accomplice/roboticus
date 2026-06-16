-- v1.2.0: spend ledger for autonomous x402 micropayments.
--
-- The x402 payment path only SIGNS an EIP-3009 authorization; on-chain
-- settlement happens server-side, so outgoing spend was recorded nowhere. The
-- TreasuryPolicy hourly/daily budget gates need a record of recent authorized
-- payments to sum against, and autonomous money movement needs an RCA trail
-- (Rule 14). Each row is one authorized payment: amount in integer cents
-- (Money), recipient address, and an explicit RFC3339 timestamp (TEXT, written
-- by the repo — NOT CURRENT_TIMESTAMP, whose space-separated format would not
-- compare correctly against the RFC3339 cutoffs the budget query uses).
--
-- Spend is counted at authorization (conservative: a budget can never be
-- exceeded by racing unsettled authorizations).
CREATE TABLE IF NOT EXISTS x402_payments (
    id           TEXT PRIMARY KEY,
    amount_cents INTEGER NOT NULL,
    recipient    TEXT NOT NULL,
    created_at   TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_x402_payments_created_at ON x402_payments (created_at);
