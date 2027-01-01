package pipeline

import (
	"strings"
	"unicode"

	"roboticus/internal/pipeline/turntext"
)

const (
	directCronEveryMarker       = " every "
	directCronMinutesMarker     = " minutes"
	directCronNamedMarker       = " named "
	directCronPayloadMarker     = "plain task payload "
	directCronCanonicalWildcard = "*"
)

type directCronCreateIntent struct {
	Name     string
	Schedule string
	Task     string
}

func parseDirectCronCreateIntent(content string) (directCronCreateIntent, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(content), " "))
	if lower == "" || isSchedulerInventoryRequest(lower) {
		return directCronCreateIntent{}, false
	}
	if !turntext.ContainsAny(lower, []string{"cron job", "schedule a cron", "schedule a job"}...) {
		return directCronCreateIntent{}, false
	}
	if !turntext.ContainsAny(lower, []string{"create", "schedule", "set up", "setup", "add"}...) {
		return directCronCreateIntent{}, false
	}
	name := extractDirectCronName(content)
	task := extractDirectCronTask(content)
	schedule := extractDirectCronEveryMinutesSchedule(lower)
	if name == "" || task == "" || schedule == "" {
		return directCronCreateIntent{}, false
	}
	return directCronCreateIntent{Name: name, Schedule: schedule, Task: task}, true
}

func parseDirectCronAliasCreateIntent(content string, sess *Session) (directCronCreateIntent, bool) {
	if sess == nil {
		return directCronCreateIntent{}, false
	}
	current := strings.ToLower(strings.Join(strings.Fields(content), " "))
	if current == "" || !turntext.ContainsAny(current, []string{"create", "set up", "setup", "schedule"}...) {
		return directCronCreateIntent{}, false
	}
	for i := len(sess.Messages()) - 1; i >= 0; i-- {
		msg := sess.Messages()[i]
		if strings.ToLower(msg.Role) != "user" {
			continue
		}
		alias, schedule, task := extractDirectCronAliasDefinition(msg.Content)
		if alias == "" || schedule == "" || task == "" {
			continue
		}
		if strings.Contains(current, strings.ToLower(alias)) {
			return directCronCreateIntent{Name: alias, Schedule: schedule, Task: task}, true
		}
	}
	return directCronCreateIntent{}, false
}

func extractDirectCronAliasDefinition(content string) (alias, schedule, task string) {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "means a cron job") {
		return "", "", ""
	}
	alias = extractQuotedCronAlias(content)
	if alias == "" {
		return "", "", ""
	}
	schedule = extractDirectCronEveryMinutesSchedule(lower)
	task = extractDirectCronTask(content)
	return alias, schedule, task
}

func extractQuotedCronAlias(content string) string {
	for _, quote := range []string{"'", "\"", "`"} {
		start := strings.Index(content, quote)
		if start < 0 {
			continue
		}
		rest := content[start+len(quote):]
		end := strings.Index(rest, quote)
		if end <= 0 {
			continue
		}
		value := strings.TrimSpace(rest[:end])
		if value != "" {
			return strings.TrimFunc(value, trimCronBoundaryRune)
		}
	}
	return ""
}

func extractDirectCronName(content string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, directCronNamedMarker)
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(content[idx+len(directCronNamedMarker):])
	end := len(value)
	for _, marker := range []string{" every ", " with ", " to ", " that "} {
		if markerIdx := strings.Index(strings.ToLower(value), marker); markerIdx >= 0 && markerIdx < end {
			end = markerIdx
		}
	}
	return strings.TrimFunc(strings.TrimSpace(value[:end]), trimCronBoundaryRune)
}

func extractDirectCronTask(content string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, directCronPayloadMarker)
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(content[idx+len(directCronPayloadMarker):])
	end := len(value)
	for _, marker := range []string{" and ", " then ", " with "} {
		if markerIdx := strings.Index(strings.ToLower(value), marker); markerIdx >= 0 && markerIdx < end {
			end = markerIdx
		}
	}
	return strings.TrimFunc(strings.TrimSpace(value[:end]), trimCronBoundaryRune)
}

func extractDirectCronEveryMinutesSchedule(lower string) string {
	idx := strings.Index(lower, directCronEveryMarker)
	if idx < 0 {
		return ""
	}
	rest := lower[idx+len(directCronEveryMarker):]
	end := strings.Index(rest, directCronMinutesMarker)
	if end < 0 {
		return ""
	}
	count := strings.TrimSpace(rest[:end])
	if count == "" {
		return ""
	}
	for _, r := range count {
		if !unicode.IsDigit(r) {
			return ""
		}
	}
	return "*/" + count + " " + strings.Join([]string{
		directCronCanonicalWildcard,
		directCronCanonicalWildcard,
		directCronCanonicalWildcard,
		directCronCanonicalWildcard,
	}, " ")
}

func trimCronBoundaryRune(r rune) bool {
	return unicode.IsSpace(r) || r == '"' || r == '\'' || r == '`' || r == '.' || r == ',' || r == ':' || r == ';'
}

func directSchedulerDelivery(pc *pipelineContext) (mode, channel, recipient string) {
	if pc == nil {
		return "none", "", ""
	}
	recipient = strings.TrimSpace(pc.input.ChatID)
	if recipient == "" {
		recipient = strings.TrimSpace(pc.input.SenderID)
	}
	channel = strings.TrimSpace(pc.input.Platform)
	if channel == "" {
		channel = strings.TrimSpace(pc.cfg.ChannelLabel)
	}
	if channel == "" || recipient == "" {
		return "none", "", ""
	}
	return "push", channel, recipient
}
