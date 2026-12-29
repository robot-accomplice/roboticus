-- Photo description in idle curation (dreaming plan phase 1, issue #32).
--
-- WHY. A photo the principal sends is stored as a placeholder ("[image: name.jpg]") plus the image
-- bytes in content_parts_json. Fact extraction read only the placeholder, so it found no fact in a
-- photo. Curation now asks a model that reads images to describe each photo, and fact extraction
-- reads that description with the message.
--
-- image_description_log has one row for each principal message with a photo that curation has
-- tried. It holds the description, and the record to find the cause of a wrong one: the request
-- (with each image replaced by its sha256, since the bytes are in session_messages), the reply,
-- the model and the time. A message with a row whose status is 'ok' or whose attempts reached the
-- limit is not sent again.
--   status: ok | error | cancelled ('cancelled': a turn started, not an attempt)
CREATE TABLE IF NOT EXISTS image_description_log (
    message_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    status TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    description TEXT,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
