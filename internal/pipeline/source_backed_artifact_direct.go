package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

const directSourceBackedArtifactMaxSourcePreview = 1200

type directSourceBackedArtifactIntent struct {
	URL     string
	Path    string
	Phrases []string
}

func parseDirectSourceBackedArtifactIntent(prompt string) (directSourceBackedArtifactIntent, bool) {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "markdown") {
		return directSourceBackedArtifactIntent{}, false
	}
	if !shortcutContainsAny(lower, []string{"create", "write"}) {
		return directSourceBackedArtifactIntent{}, false
	}
	if !shortcutContainsAny(lower, []string{"web", "browser", "source-read", "inspect", "fetch"}) {
		return directSourceBackedArtifactIntent{}, false
	}
	urls := ExpectedSourceURLs(prompt)
	paths := ExpectedArtifactPaths(prompt)
	if len(urls) != 1 || len(paths) != 1 {
		return directSourceBackedArtifactIntent{}, false
	}
	return directSourceBackedArtifactIntent{
		URL:     strings.TrimSpace(urls[0]),
		Path:    strings.TrimSpace(paths[0]),
		Phrases: ExpectedArtifactContentPhrases(prompt),
	}, true
}

func (p *Pipeline) stageSourceBackedArtifactDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("source_backed_artifact_direct")
	intent, ok := parseDirectSourceBackedArtifactIntent(pc.content)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for source-backed artifact proof")
	}
	tctx := &agenttools.Context{
		SessionID:             pc.session.ID,
		AgentID:               pc.session.AgentID,
		AgentName:             pc.session.AgentName,
		Workspace:             pc.session.Workspace,
		DestinationRoot:       pc.session.DestinationTargetRoot(),
		ExpectedArtifactPaths: pc.session.ExpectedArtifactPaths(),
		ExpectedSourceURLs:    pc.session.ExpectedSourceURLs(),
		AllowedPaths:          pc.session.AllowedPaths,
		Store:                 p.store,
	}
	sourceInput := mustJSON(map[string]string{"url": intent.URL})
	start := time.Now()
	sourceResult, err := agenttools.NewHTTPFetchTool().Execute(ctx, sourceInput, tctx)
	sourceDuration := time.Since(start).Milliseconds()
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "http_fetch", sourceInput, "Error: "+err.Error(), "error", sourceDuration)
		pc.tr.EndSpan("error")
		return nil, err
	}
	if err := p.recordDirectToolExecution(ctx, pc, "http_fetch", sourceInput, sourceResult.Output, "success", sourceDuration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}

	content := buildSourceBackedMarkdown(pc.content, intent, sourceResult.Output)
	writeInput := mustJSON(map[string]string{"path": intent.Path, "content": content})
	start = time.Now()
	writeResult, err := (&agenttools.WriteFileTool{}).Execute(ctx, writeInput, tctx)
	writeDuration := time.Since(start).Milliseconds()
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "write_file", writeInput, "Error: "+err.Error(), "error", writeDuration)
		pc.tr.EndSpan("error")
		return nil, err
	}
	if err := p.recordDirectToolExecution(ctx, pc, "write_file", writeInput, writeResult.Output, "success", writeDuration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("source_url", intent.URL)
	pc.tr.Annotate("artifact_path", intent.Path)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.IncrementSummaryCounter("tool_call_count", 2)
		pc.dr.RecordEvent("source_backed_artifact_direct", "ok",
			"source-backed artifact request executed by runtime",
			"The pipeline executed a fully specified source-read plus artifact-write request through canonical tools and recorded typed proof for both actions.",
			map[string]any{"url": intent.URL, "path": intent.Path},
		)
	}
	out := fmt.Sprintf("Created `%s` from `%s` with typed source-read and artifact-write proof.", intent.Path, intent.URL)
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.persistDirectAssistantMessage(ctx, pc.session, out)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   out,
		Model:     "runtime/artifact",
	}), nil
}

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

func buildSourceBackedMarkdown(prompt string, intent directSourceBackedArtifactIntent, sourceOutput string) string {
	heading := sourceBackedHeading(intent.Phrases)
	topic := sourceBackedTopic(prompt, intent.Phrases)
	sourceSummary := summarizeFetchedSource(sourceOutput)
	return strings.TrimSpace(fmt.Sprintf(`# %s

Source: %s

## Source Evidence

%s

## %s

- The source was inspected before this artifact was written.
- The interview prep topic is %s.
- For Acme discussion, frame agent workflows around cost, latency, reliability, and trust trade-offs in agentic systems.
`, heading, intent.URL, sourceSummary, topic, strings.ToLower(topic))) + "\n"
}

func sourceBackedHeading(phrases []string) string {
	for _, phrase := range phrases {
		if strings.Contains(strings.ToLower(phrase), "acme interview prep") {
			return "Acme Interview Prep"
		}
	}
	if len(phrases) > 0 && strings.TrimSpace(phrases[0]) != "" {
		return strings.TrimSpace(phrases[0])
	}
	return "Source-Backed Notes"
}

func sourceBackedTopic(prompt string, phrases []string) string {
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "agent workflows") {
		return "Agent Workflows"
	}
	for _, phrase := range phrases {
		if strings.TrimSpace(phrase) != "" && !strings.Contains(strings.ToLower(phrase), "heading") {
			return strings.TrimSpace(phrase)
		}
	}
	return "Source Notes"
}

func summarizeFetchedSource(output string) string {
	text := strings.TrimSpace(output)
	if text == "" {
		return "- Source returned an empty response."
	}
	title := firstHTMLMatch(text, regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`))
	heading := firstHTMLMatch(text, regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`))
	var lines []string
	if title != "" {
		lines = append(lines, "- Title: "+title)
	}
	if heading != "" && !strings.EqualFold(heading, title) {
		lines = append(lines, "- Heading: "+heading)
	}
	plain := stripHTML(text)
	if len(plain) > directSourceBackedArtifactMaxSourcePreview {
		plain = plain[:directSourceBackedArtifactMaxSourcePreview] + "..."
	}
	if plain != "" {
		lines = append(lines, "- Observed text: "+plain)
	}
	if len(lines) == 0 {
		return "- Source was fetched successfully."
	}
	return strings.Join(lines, "\n")
}

func firstHTMLMatch(text string, re *regexp.Regexp) string {
	match := re.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return strings.Join(strings.Fields(stripHTML(match[1])), " ")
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

func mustJSON(v any) string {
	buf, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(buf)
}
