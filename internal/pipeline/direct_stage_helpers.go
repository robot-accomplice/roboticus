package pipeline

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// Shared helpers for the deterministic *_direct.go finalization stages
// (filesystem count/list/exist, architecture inspection, artifact write/blocker).
// Relocated here when the source-backed-artifact direct stage was removed in the
// 2026-06-10 brittle-phrase sweep — that stage summarized a fetched source into
// a hardcoded, operator-specific note, which is model authoring work, not a
// deterministic transform; these helpers it shared with the legitimate stages
// outlive it.

// recordDirectToolExecution persists a tool-call row for a deterministic stage
// that executed a real tool (write/read/list) so the evidence chain and
// truthfulness guards see the same proof an inference turn would record.
func (p *Pipeline) recordDirectToolExecution(ctx context.Context, pc *pipelineContext, toolName, input, output, status string, durationMs int64) error {
	if p.store == nil || pc == nil {
		return nil
	}
	err := db.NewToolsRepository(p.store).Record(ctx, db.ToolCallRow{
		ID:         pc.turnID + ":direct:" + toolName,
		TurnID:     pc.turnID,
		ToolName:   toolName,
		Input:      input,
		Output:     output,
		Status:     status,
		DurationMs: durationMs,
	})
	if err != nil {
		log.Warn().
			Err(err).
			Str("turn", pc.turnID).
			Str("tool", toolName).
			Str("status", status).
			Msg("failed to record direct tool execution")
	}
	return err
}

// declineDirectStageOnTargetError records the failed fast-path attempt (so the RCA trail shows the
// direct stage was tried and why it declined), marks the span declined, and returns (nil, nil) so
// the pipeline FALLS THROUGH to the normal tool-using path instead of aborting the turn with a raw
// error the caller surfaces as an HTTP 500.
//
// Direct stages are proof OPTIMIZATIONS: when one cannot resolve or access its target
// (out-of-sandbox or missing), that is a benign condition the general pipeline handles gracefully
// (a tool returns a clean rejection the model can explain), never a server error. RCA: the
// compression_history_filesystem_count soak 500 came from a direct stage returning ResolvePath's
// raw "absolute paths must be in allowed_paths list" error for an out-of-sandbox target. Genuine
// internal errors (nil store, failed evidence write) are NOT routed through here — they stay
// terminal.
func (p *Pipeline) declineDirectStageOnTargetError(ctx context.Context, pc *pipelineContext, toolName, input, errMsg string, durationMs int64) (*Outcome, error) {
	_ = p.recordDirectToolExecution(ctx, pc, toolName, input, "Error: "+errMsg, "error", durationMs)
	pc.tr.EndSpan("declined")
	return nil, nil
}

func mustJSON(v any) string {
	buf, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(buf)
}

var htmlMarkupRE = regexp.MustCompile(`(?is)<!--|<!doctype\b|</?[a-z][a-z0-9]*(\s[^>]*)?>`)

// containsHTMLMarkup reports whether s carries HTML tags, a doctype, or an HTML
// comment that must never be surfaced verbatim as user-facing evidence; the
// caller reduces such content to readable text via stripHTML.
func containsHTMLMarkup(s string) bool {
	return htmlMarkupRE.MatchString(s)
}

func stripHTML(text string) string {
	text = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(text)
	// Decode entities first so escaped markup (&lt;script&gt;) is neutralized by
	// the strips below instead of re-forming into live markup after them.
	text = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#39;", "'", "&quot;", `"`).Replace(text)
	// Comments and doctype declarations may arrive unterminated (no closing -->
	// or >), so match through the closing delimiter OR end of string; otherwise a
	// bare "<!--" or "<!doctype" opener survives and leaks as user-facing markup.
	text = regexp.MustCompile(`(?is)<!--.*?(?:-->|$)`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<!doctype\b[^>]*>?`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?s)<[^>]+>`).ReplaceAllString(text, " ")
	return strings.Join(strings.Fields(text), " ")
}
