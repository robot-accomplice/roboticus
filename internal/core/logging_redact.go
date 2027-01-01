// logging_redact.go — the last place a credential can be stopped before it is written down.
//
// WHY THIS IS AT THE WRITER AND NOT AT THE CALL SITES, stated plainly because the alternative was
// tried and is what produced the defect:
//
// A Google embedding request carries its key in the URL (`?key=…`), and the handler logged
// `log.Warn().Err(err)` on any transport failure. Go wraps those in *url.Error, whose Error() string
// embeds the FULL request URL — so a timeout or a DNS blip wrote a live API key into the log. Two
// commits edited that exact function without seeing it, which is the tell: the leak is not visible
// from the call site, because the call site never mentions the key.
//
// Query-parameter auth is also not something to remove. `AuthMode == "query"` is a provider setting
// some APIs genuinely require, so keys will keep appearing in URLs, and URLs will keep appearing in
// wrapped errors. Fixing the two call sites found today leaves the class open.
//
// The redaction patterns already existed and already match these shapes; nothing had ever connected
// them to the logging path. A zerolog Hook cannot do it — hooks may add fields, not rewrite the ones
// already on the event — so the seam is the io.Writer underneath the logger. zerolog serialises each
// event to JSON and writes it, so wrapping that writer sees every field of every log line from every
// call site, including ones not yet written.
//
// Redacting JSON as text is safe here BY CONSTRUCTION rather than by luck: every replacement is a
// bare `[REDACTED:…]` token with no quotes or backslashes, and the keyword/value patterns capture
// the key and delimiter in group 1 and replace only the value. The envelope survives, which
// LogRingBuffer depends on because it parses these lines back.
package core

import (
	"io"

	"roboticus/internal/redact"
)

// redactingWriter scrubs credentials from serialised log events before they reach any destination.
type redactingWriter struct{ w io.Writer }

// newRedactingLogWriter wraps w so no credential survives to a log destination. It is applied once,
// beneath the logger, so console output, the log file and the in-memory sink are all covered by the
// same pass — a scrub applied to only one of them is the shape that leaks into whichever one nobody
// was looking at.
func newRedactingLogWriter(w io.Writer) io.Writer { return &redactingWriter{w: w} }

func (rw *redactingWriter) Write(p []byte) (int, error) {
	scrubbed, hits := redact.Credentials(string(p))
	if len(hits) == 0 {
		return rw.w.Write(p)
	}
	// Report the CALLER'S byte count, not the scrubbed one. A redacted line is usually shorter, and
	// an io.Writer that returns n < len(p) with a nil error is a short write: callers are entitled
	// to treat that as an error and retry, which would log the line twice.
	if _, err := rw.w.Write([]byte(scrubbed)); err != nil {
		return 0, err
	}
	return len(p), nil
}
