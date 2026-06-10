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
// a hardcoded Acme/agent-economics note, which is model authoring work, not a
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
