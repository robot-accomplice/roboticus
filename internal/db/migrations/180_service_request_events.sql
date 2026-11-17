-- Service request transition audit trail.
--
-- WHY. A service request is a sale: quoted -> paid -> worked -> fulfilled. Each step moves money or
-- delivers paid work, so each attempt must leave a record: who tried it (source), from which state,
-- to which state, whether the guard accepted or refused it, why, and the exact proof offered
-- (evidence_json). Without it a refused "mark paid" probe and a real payment look the same after
-- the fact, and a wrong fulfillment cannot be traced to the call that caused it.
--
-- NO FOREIGN KEY on request_id. A refused transition for an id that does not exist is still a
-- probe worth recording, and the trail must survive the row it describes.
--
-- The table is financial evidence, so it is classed with service_requests on the financial window.
CREATE TABLE IF NOT EXISTS service_request_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id    TEXT NOT NULL,
    from_status   TEXT NOT NULL DEFAULT '',
    to_status     TEXT NOT NULL,
    outcome       TEXT NOT NULL CHECK(outcome IN ('accepted', 'refused')),
    reason        TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(evidence_json)),
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_service_request_events_request ON service_request_events(request_id, id);
