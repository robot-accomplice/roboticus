// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"encoding/json"
	"roboticus/internal/textutil"
	"slices"
	"strings"
	"unicode"
)

func validateMutationToolContract(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "cron" {
		return "", false
	}
	var payload struct {
		Action string `json:"action"`
		Task   string `json:"task"`
	}
	if err := json.Unmarshal([]byte(args), &payload); err != nil {
		return "", false
	}
	if strings.TrimSpace(strings.ToLower(payload.Action)) != "create" {
		return "", false
	}
	task := strings.TrimSpace(payload.Task)
	if task == "" {
		return "", false
	}
	if mutationPayloadGroundedInUserContext(task, recentUserContextByBudget(session, 12, 4000)) {
		return "", false
	}
	return "error: cron create requires a concrete task/payload grounded in the current request or recent session context; ask the operator what task should run before scheduling", true
}

func normalizeMemoryRecallArgsFromSession(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "recall_memory" || session == nil {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "query")) != "" {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "memory_id")) != "" {
		return args, false // a precise id needs no topic backfill
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "tool_call_id")) != "" {
		return args, false // a tool-result recall by id must not backfill a topic query (#263)
	}
	if rawQueries, ok := fields["queries"]; ok && len(strings.TrimSpace(string(rawQueries))) > 2 {
		return args, false // explicit batch queries need no topic backfill
	}
	query := strings.TrimSpace(lastUserContent(session))
	if query == "" {
		return args, false
	}
	// Never backfill recall_memory with synthetic agency/subagent delegation wrappers
	// (e.g. "[Delegated to agency] Autonomous agency action approved by runtime policy..."):
	// searching memory for that boilerplate returns identical noise and feeds recall loops.
	if strings.HasPrefix(query, "[Delegated to ") {
		return args, false
	}
	encoded, err := json.Marshal(query)
	if err != nil {
		return args, false
	}
	fields["query"] = encoded
	encodedArgs, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encodedArgs), true
}

func normalizeCronCreateArgsFromSession(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "cron" || session == nil {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	action := cronJSONFieldString(fields, "action")
	if action == "" {
		action = cronJSONFieldString(fields, "subcommand")
	}
	normalizedAction := strings.ToLower(strings.TrimSpace(action))
	if normalizedAction != "" && normalizedAction != "create" {
		return args, false
	}
	def, ok := findCronAliasDefinitionForCurrentTurn(session)
	if !ok || strings.TrimSpace(def.task) == "" {
		return args, false
	}
	if normalizedAction == "" && !currentPromptAsksToCreateCronAlias(session, def.alias) {
		return args, false
	}
	if normalizedAction == "" {
		encoded, err := json.Marshal("create")
		if err != nil {
			return args, false
		}
		fields["action"] = encoded
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "name")) == "" && strings.TrimSpace(def.alias) != "" {
		encoded, err := json.Marshal(def.alias)
		if err != nil {
			return args, false
		}
		fields["name"] = encoded
	}
	encodedTask, err := json.Marshal(def.task)
	if err != nil {
		return args, false
	}
	fields["task"] = encodedTask
	if strings.TrimSpace(cronJSONFieldString(fields, "schedule")) == "" && strings.TrimSpace(def.schedule) != "" {
		encoded, err := json.Marshal(def.schedule)
		if err != nil {
			return args, false
		}
		fields["schedule"] = encoded
	}
	if limit, ok := fields["limit"]; ok && !jsonNumberOrNull(limit) {
		delete(fields, "limit")
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encoded), true
}

func jsonNumberOrNull(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return true
	}
	if trimmed == "" || trimmed[0] == '"' {
		return false
	}
	var number json.Number
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&number); err == nil {
		return true
	}
	return false
}

func currentPromptAsksToCreateCronAlias(session *Session, alias string) bool {
	current := strings.ToLower(currentUserPrompt(session))
	alias = strings.ToLower(strings.TrimSpace(alias))
	if current == "" || alias == "" || !strings.Contains(current, alias) {
		return false
	}
	return strings.Contains(current, "create") || strings.Contains(current, "set up") || strings.Contains(current, "setup") || strings.Contains(current, "schedule")
}

type cronAliasDefinition struct {
	alias    string
	task     string
	schedule string
}

func findCronAliasDefinitionForCurrentTurn(session *Session) (cronAliasDefinition, bool) {
	current := strings.ToLower(currentUserPrompt(session))
	if strings.TrimSpace(current) == "" {
		return cronAliasDefinition{}, false
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		def, ok := parseCronAliasDefinition(msgs[i].Content)
		if !ok {
			continue
		}
		if strings.Contains(current, strings.ToLower(def.alias)) {
			return def, true
		}
	}
	return cronAliasDefinition{}, false
}

func parseCronAliasDefinition(content string) (cronAliasDefinition, bool) {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, " means ") || !strings.Contains(lower, "cron job") {
		return cronAliasDefinition{}, false
	}
	alias := extractSingleQuotedText(content)
	if alias == "" {
		before, _, ok := strings.Cut(content, " means ")
		if !ok {
			return cronAliasDefinition{}, false
		}
		alias = strings.TrimSpace(strings.TrimPrefix(before, "For the rest of this session,"))
	}
	task := extractAfterMarker(content, "plain task payload ")
	if alias == "" || task == "" {
		return cronAliasDefinition{}, false
	}
	def := cronAliasDefinition{alias: alias, task: task}
	if cadence := extractEveryNMinutesSchedule(lower); cadence != "" {
		def.schedule = cadence
	}
	return def, true
}

func currentUserPrompt(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for _, msg := range slices.Backward(msgs) {
		if msg.Role == "user" {
			return msg.Content
		}
	}
	return ""
}

func extractSingleQuotedText(content string) string {
	_, after, ok := strings.Cut(content, "'")
	if !ok {
		return ""
	}
	rest := after
	before, _, ok := strings.Cut(rest, "'")
	if !ok {
		return ""
	}
	return strings.TrimSpace(before)
}

func extractAfterMarker(content, marker string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(content[idx+len(marker):])
	value = strings.Trim(value, ".!?;:, \t\r\n")
	if split := strings.Fields(value); len(split) > 0 {
		limit := len(split)
		for i, token := range split {
			trimmed := strings.Trim(strings.ToLower(token), ".!?;:,")
			if trimmed == "do" || trimmed == "briefly" {
				limit = i
				break
			}
		}
		value = strings.Join(split[:limit], " ")
	}
	return strings.Trim(value, ".!?;:, \t\r\n")
}

func extractEveryNMinutesSchedule(lower string) string {
	const everyMarker = "every "
	const minutesMarker = " minutes"
	_, after, ok := strings.Cut(lower, everyMarker)
	if !ok {
		return ""
	}
	rest := after
	before, _, ok := strings.Cut(rest, minutesMarker)
	if !ok {
		return ""
	}
	count := strings.TrimSpace(before)
	if count == "" {
		return ""
	}
	for _, r := range count {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "*/" + count + " * * * *"
}

func cronJSONFieldString(fields map[string]json.RawMessage, key string) string {
	raw, ok := fields[key]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func recentUserContextByBudget(session *Session, limitMessages, maxChars int) string {
	if session == nil || limitMessages <= 0 || maxChars <= 0 {
		return ""
	}
	msgs := session.Messages()
	parts := make([]string, 0, limitMessages)
	used := 0
	for i := len(msgs) - 1; i >= 0 && len(parts) < limitMessages; i-- {
		if msgs[i].Role == "user" {
			content := strings.TrimSpace(msgs[i].Content)
			if content == "" {
				continue
			}
			if used+len(content) > maxChars {
				remaining := maxChars - used
				if remaining <= 0 {
					break
				}
				content = textutil.TruncateBytes(content, remaining)
			}
			parts = append(parts, content)
			used += len(content)
		}
	}
	return strings.Join(parts, "\n")
}

func mutationPayloadGroundedInUserContext(payload, context string) bool {
	payloadTokens := meaningfulMutationTokens(payload)
	if len(payloadTokens) == 0 {
		return false
	}
	contextTokens := meaningfulMutationTokens(context)
	if len(contextTokens) == 0 {
		return false
	}
	for token := range payloadTokens {
		if contextTokens[token] {
			return true
		}
	}
	return false
}

func meaningfulMutationTokens(text string) map[string]bool {
	tokens := make(map[string]bool)
	for _, raw := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(raw) < 3 || mutationGroundingStopwords[raw] {
			continue
		}
		tokens[raw] = true
	}
	return tokens
}

var mutationGroundingStopwords = map[string]bool{
	"cron": true, "job": true, "jobs": true, "schedule": true, "scheduled": true,
	"every": true, "minute": true, "minutes": true, "hour": true, "hours": true,
	"run": true, "runs": true, "running": true, "task": true, "payload": true,
	"create": true, "created": true, "named": true, "name": true, "tell": true,
	"exactly": true, "what": true, "the": true, "and": true, "that": true,
}
