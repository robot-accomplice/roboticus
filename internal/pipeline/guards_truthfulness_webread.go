// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	"net/url"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func liveWebReadValueGroundingRequired(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if webReadEvidenceGroundingEnforcementSkipped(ctx) {
		return false
	}
	if ctx.HasIntent("current_events") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	if lower == "" {
		return false
	}
	if len(ExpectedSourceURLs(ctx.UserPrompt)) > 0 || len(ExpectedSourceURLs(ctx.OriginalUserPrompt)) > 0 {
		return true
	}
	explicitWebReadMarkers := []string{
		"use a browser", "browser tool", "open http", "fetch http",
		"web-read", "source-read", "report the observed", "observed page",
		"page title", "verify whether web access works",
	}
	if containsAnyMarker(lower, explicitWebReadMarkers) {
		return true
	}
	liveMarkers := []string{
		"right now", "today", "latest", "live",
		"weather", "forecast", "temperature", "rain", "snow", "storm", "thunderstorm",
		"flight", "airport", "departures", "arrivals", "delay", "delays", "cancellations", "disruptions",
		"price", "score", "news", "status",
	}
	return containsAnyMarker(lower, liveMarkers)
}

func webReadEvidenceGroundingEnforcementSkipped(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	return strings.Contains(lower, "current-turn continuation context") ||
		strings.Contains(lower, "user follow-up is a state-based continuation") ||
		strings.Contains(lower, "user follow-up is a pending-action continuation") ||
		strings.Contains(lower, "execute the resolved pending action") ||
		strings.Contains(lower, "resolved pending action:") ||
		strings.Contains(lower, "continue from that exact pending action") ||
		strings.Contains(lower, "continue the exact pending action")
}

// webReadEvidenceLacksUsableContent reports whether a web-read tool output
// carries no readable content to ground an answer on — an empty body, a result
// that is only HTTP transport status (URL/status/header lines), or a Wikipedia
// REST "no-extract" payload (the fetched page has no prose body). Such a fetch
// completed at the transport layer but yields nothing to synthesize from, so it
// must not count as successful web-read evidence or contribute grounding
// markers; otherwise the agent can "ground" an answer by merely echoing the
// empty source's URL.
func webReadEvidenceLacksUsableContent(output string) bool {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return true
	}
	if agenttools.WebReadOutputHasOnlyTransportStatus(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, `"type":"no-extract"`) ||
		strings.Contains(lower, `"type": "no-extract"`)
}

func hasSuccessfulWebSourceReadEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if toolResultSignalsFailure(tr) {
			continue
		}
		if !webReadEvidenceLacksUsableContent(tr.Output) {
			return true
		}
	}
	return false
}

func successfulWebReadEvidenceMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		output := strings.TrimSpace(tr.Output)
		if output == "" || webReadEvidenceLacksUsableContent(output) {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "page url", "url", "source url":
				markers = appendWebEvidenceURLMarkers(markers, value)
			case "page title", "title":
				markers = appendMeaningfulMarker(markers, value)
			}
		}
		for _, rawURL := range webEvidenceURLRE.FindAllString(output, -1) {
			markers = appendWebEvidenceURLMarkers(markers, rawURL)
		}
	}
	return uniqueMeaningfulMarkers(markers)
}

func successfulWebReadEvidenceGroundingMarkers(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	markers := successfulWebReadEvidenceValueMarkers(ctx.ToolResults)
	if len(markers) > 0 {
		return markers
	}
	markers = successfulWebReadEvidenceContextMarkers(ctx.ToolResults)
	if len(markers) > 0 {
		return markers
	}
	if currentInfoWebReadValueGroundingRequired(ctx) {
		return nil
	}
	return successfulWebReadEvidenceMarkers(ctx.ToolResults)
}

func currentInfoWebReadValueGroundingRequired(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if ctx.HasIntent("current_events") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	if lower == "" {
		return false
	}
	liveMarkers := []string{
		"right now", "today", "latest", "live",
		"weather", "forecast", "temperature", "rain", "snow", "storm", "thunderstorm",
		"flight", "airport", "departures", "arrivals", "delay", "delays", "cancellations", "disruptions",
		"route", "trip", "traffic", "road conditions", "price", "score", "news", "status",
	}
	return containsAnyMarker(lower, liveMarkers)
}

func successfulWebReadEvidenceValueMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		if webReadEvidenceLacksUsableContent(tr.Output) {
			continue
		}
		summary := firstWebEvidenceSummaryLine(tr.Output)
		if summary == "" {
			continue
		}
		markers = appendMeaningfulMarker(markers, summary)
		for _, token := range strings.Fields(summary) {
			markers = appendMeaningfulMarker(markers, strings.Trim(token, " \t,.;:()[]{}"))
		}
		markers = appendStructuredScalarEvidenceMarkers(markers, tr.Output)
	}
	return uniqueMeaningfulMarkers(markers)
}

func appendStructuredScalarEvidenceMarkers(markers []string, output string) []string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t,")), ":")
		if !ok {
			continue
		}
		key = strings.Trim(key, " \t`'\"")
		value = strings.Trim(value, " \t`'\",")
		if key == "" || value == "" || !webEvidenceScalarKeyUseful(key) {
			continue
		}
		markers = appendEvidencePhraseMarkers(markers, key)
		markers = appendEvidencePhraseMarkers(markers, value)
	}
	return markers
}

func webEvidenceScalarKeyUseful(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "observation_time", "time", "temp_c", "temp_f", "temperature", "weatherdesc", "humidity",
		"visibility", "windspeedkmph", "winddir16point", "precipmm", "uvindex", "date":
		return true
	default:
		return false
	}
}

func successfulWebReadEvidenceContextMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		output := strings.TrimSpace(tr.Output)
		if output == "" {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t")), ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "page title", "title":
				markers = appendEvidencePhraseMarkers(markers, value)
			case "page url", "url", "source url":
				markers = appendURLPhraseMarkers(markers, value)
			}
		}
		for _, rawURL := range webEvidenceURLRE.FindAllString(output, -1) {
			markers = appendURLPhraseMarkers(markers, rawURL)
		}
	}
	return uniqueMeaningfulMarkers(markers)
}

func appendWebEvidenceURLMarkers(markers []string, raw string) []string {
	raw = strings.Trim(strings.TrimSpace(raw), ".,;")
	if raw == "" {
		return markers
	}
	markers = appendMeaningfulMarker(markers, raw)
	markers = appendMeaningfulMarker(markers, strings.TrimRight(raw, "/"))
	if host := hostFromHTTPURL(raw); host != "" {
		markers = appendMeaningfulMarker(markers, host)
		markers = appendMeaningfulMarker(markers, strings.TrimPrefix(host, "www."))
	}
	return markers
}

func appendURLPhraseMarkers(markers []string, raw string) []string {
	raw = strings.Trim(strings.TrimSpace(raw), ".,;")
	if raw == "" {
		return markers
	}
	parsed, err := url.Parse(raw)
	if err == nil {
		markers = appendEvidencePhraseMarkers(markers, parsed.Path)
		markers = appendEvidencePhraseMarkers(markers, parsed.RawQuery)
	}
	decoded, err := url.QueryUnescape(raw)
	if err == nil {
		markers = appendEvidencePhraseMarkers(markers, decoded)
	}
	return markers
}

func appendEvidencePhraseMarkers(markers []string, text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return markers
	}
	replacer := strings.NewReplacer(
		"Google Maps", " ",
		"https", " ",
		"http", " ",
		"www", " ",
		"com", " ",
		"maps", " ",
		"google", " ",
		"dir", " ",
		"data", " ",
		"api", " ",
		"query", " ",
		"entry", " ",
		"travelmode", " ",
	)
	normalized := replacer.Replace(text)
	fields := strings.FieldsFunc(normalized, func(r rune) bool {
		return (r < 'A' || r > 'Z') &&
			(r < 'a' || r > 'z') &&
			(r < '0' || r > '9') &&
			r != '\'' &&
			r != '-'
	})
	for _, field := range fields {
		field = strings.Trim(field, " \t,.;:()[]{}'\"")
		if len(field) < 4 || evidenceContextStopWord(field) {
			continue
		}
		markers = appendMeaningfulMarker(markers, field)
	}
	return markers
}

func evidenceContextStopWord(token string) bool {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "route", "routepreview", "search", "place", "direction", "directions", "destination", "origin",
		"maps", "google", "travelmode", "driving", "walking", "bicycling", "transit", "unknown",
		"from", "nach", "with", "without", "this", "that", "today", "trip":
		return true
	default:
		return false
	}
}

func hostFromHTTPURL(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	host := strings.SplitN(trimmed, "/", 2)[0]
	host = strings.TrimSpace(host)
	if host == "" || strings.Contains(host, " ") {
		return ""
	}
	return host
}

func appendMeaningfulMarker(markers []string, marker string) []string {
	marker = strings.TrimSpace(marker)
	if len(marker) < 4 {
		return markers
	}
	return append(markers, marker)
}

func uniqueMeaningfulMarkers(markers []string) []string {
	seen := map[string]bool{}
	var unique []string
	for _, marker := range markers {
		key := strings.ToLower(strings.TrimSpace(marker))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, marker)
	}
	return unique
}

func contentMentionsAnyMarker(content string, markers []string) bool {
	lower := strings.ToLower(content)
	for _, marker := range markers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}
