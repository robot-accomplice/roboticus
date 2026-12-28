package tools

import (
	"encoding/json"
	"strings"

	"kopos/internal/pathargs"
)

// OperationClass captures the kind of real-world effect a tool can have.
// The pipeline uses this to keep tool selection and proof-of-work rules
// aligned to one authoritative tool-semantics map instead of scattering
// ad hoc name checks across routing, guards, and UI.
type OperationClass string

type ReplayClass string

const (
	OperationUnknown             OperationClass = "unknown"
	OperationInspection          OperationClass = "inspection"
	OperationRuntimeContextRead  OperationClass = "runtime_context_read"
	OperationArtifactRead        OperationClass = "artifact_read"
	OperationWorkspaceInspect    OperationClass = "workspace_inspect"
	OperationCapabilityInventory OperationClass = "capability_inventory"
	OperationTaskInspection      OperationClass = "task_inspection"
	OperationArtifactWrite       OperationClass = "artifact_write"
	OperationAuthorityWrite      OperationClass = "authority_write"
	OperationScheduling          OperationClass = "scheduling"
	OperationExecution           OperationClass = "execution"
	OperationMemoryRead          OperationClass = "memory_read"
	OperationDelegation          OperationClass = "delegation"
	OperationConfigWrite         OperationClass = "config_write"
	// OperationDataRead covers reads against the hippocampus / structured
	// data store (e.g. query_table) and the Slack read tools. Their output is
	// marked untrusted (ReturnsThirdPartyText). Treated as read-only exploration for
	// replay and admission purposes.
	OperationDataRead OperationClass = "data_read"
	// OperationDataWrite covers schema or row mutations against the
	// hippocampus (create_table, insert_row, alter_table, drop_table).
	// Replay-protected; counts as execution progress.
	OperationDataWrite OperationClass = "data_write"
	// OperationWebRead covers external HTTP reads (web_search, http_fetch).
	// Treated as read-only exploration; admitted in inspection and
	// analysis-authoring profiles where external context is useful.
	OperationWebRead OperationClass = "web_read"
	// OperationWebActuate covers mutating browser interactions (clicking, typing,
	// form-filling, file uploads, script evaluation, tab close). Kept distinct from
	// OperationExecution (shell/bash) so web-actuation turns enforce their own
	// required-action-evidence and priority rules without pulling in bash (KOP-83).
	OperationWebActuate OperationClass = "web_actuate"

	ReplayUnknown   ReplayClass = "unknown"
	ReplaySafe      ReplayClass = "safe"
	ReplayProtected ReplayClass = "protected"
)

// MCPToolName builds the namespaced registry/display name for an MCP tool:
// mcp__<server>__<tool>. Namespacing prevents collisions when two servers expose
// the same bare tool name. The server segment is sanitized so it cannot contain
// the "__" separator (which would break bareMCPToolName's round-trip).
func MCPToolName(server, tool string) string {
	server = strings.ReplaceAll(strings.TrimSpace(server), "__", "_")
	return "mcp__" + server + "__" + strings.TrimSpace(tool)
}

// bareMCPToolName strips the MCP namespace from a tool name. MCP tools register
// as mcp__server__tool; the bare tool name (the part after the server segment) is
// what carries the operation semantics. Non-MCP names are returned unchanged.
func bareMCPToolName(name string) string {
	if !strings.HasPrefix(name, "mcp__") {
		return name
	}
	parts := strings.SplitN(name, "__", 3)
	if len(parts) == 3 && parts[2] != "" {
		return parts[2]
	}
	return name
}

// OperationClassForName returns the central semantic classification for a tool.
// Unknown names intentionally degrade to OperationUnknown rather than being
// guessed from prompt text at the point of use. MCP tools (mcp__server__tool)
// are classified by their bare tool name so namespaced web/execution tools are
// recognized instead of degrading to Unknown.
func OperationClassForName(name string) OperationClass {
	switch bareMCPToolName(strings.TrimSpace(strings.ToLower(name))) {
	case "obsidian_write", "write_file", "edit_file", "compose-skill":
		// compose-skill creates/updates a runtime skill (RiskDangerous, persists a
		// skill artifact) — it is a write, not capability inventory. Misclassifying
		// it read-only let it pass the read-only agency surface (the D1 fail-open
		// class, on the allowlist side).
		return OperationArtifactWrite
	case "read_file":
		return OperationArtifactRead
	case "ingest_policy":
		return OperationAuthorityWrite
	case "cron":
		return OperationScheduling
	case "get_runtime_context":
		return OperationRuntimeContextRead
	case "glob_files", "list_directory", "search_files", "inventory_projects":
		return OperationWorkspaceInspect
	case "get_channel_health", toolNameReadInbox, "recommend_local_model",
		toolNameSearchMail, "read_mail", toolNameListMailFolders,
		// The calendar reads were classified nowhere, so they fell to
		// OperationUnknown. filterReadOnlyToolDefs fails CLOSED, so that dropped all
		// three from EVERY read-only surface, and turnpolicy.ToolAllowedForPolicy rejects
		// OperationUnknown on every focused profile, so they were invisible there too.
		// The EA could not read the diary it was built to manage. Same defect shape as
		// browser_close_tab below.
		//
		// Classifying them here makes ReturnsThirdPartyText stop marking them by the
		// OperationUnknown default, so calendar_list_events and calendar_read_event are
		// added to thirdPartyTextTools to keep the untrusted label. calendar_free_time
		// returns computed start/end timestamps only and carries no third-party text.
		"calendar_list_events", "calendar_read_event", "calendar_free_time":
		return OperationInspection
	case "set_local_model":
		return OperationConfigWrite
	case "task-status", "list-open-tasks", "get_subagent_status":
		return OperationTaskInspection
	case "list-subagent-roster", "list-available-skills",
		"introspect", "introspection",
		// get_tool_list is request_tools' sibling: both describe the agent's OWN tool
		// surface and neither observes anything about the world. It was classified
		// nowhere, so it fell to OperationUnknown and was invisible to
		// the answer filters -- which is how "No tools match \"sum\". Try a broader
		// query" was joined into a user's answer to "What is 2+2? One word."
		"request_tools", "get_tool_list", SearchCapabilitiesName:
		return OperationCapabilityInventory
	case toolNameRecallMemory, "get_memory_stats",
		"query_knowledge_graph", "find_workflow",
		"search_kopos_product_knowledge":
		return OperationMemoryRead
	case "compose-subagent", "orchestrate-subagents", "retry-task":
		return OperationDelegation
	case "bash", "echo":
		return OperationExecution
	case "query_table", "slack_list_channels", "slack_list_users", "slack_read_channel",
		"slack_read_thread", "slack_search_messages":
		return OperationDataRead
	case "create_table", "insert_row", "alter_table", "drop_table",
		// move_mail and archive_mail change where the operator finds mail;
		// send_email writes a message that cannot be taken back; draft_email
		// writes a message into the operator's mailbox.
		"move_mail", "archive_mail", toolNameSendEmail, "draft_email",
		// Slack writes act as the EA in Slack. Their output is ids Slack returns, not
		// third-party text.
		"slack_post_message", "slack_add_reaction", "slack_join_channel", "slack_open_dm",
		// A calendar write acts in the operator's calendar and other people see it.
		// calendar_cancel_event cannot be taken back. They were classified nowhere, so
		// they fell to OperationUnknown, which every focused profile rejects.
		//
		// Unlike the Slack writes, these do NOT return ids only: refuseIfBusy puts the
		// clashing events into the refusal, with the title, description, location,
		// organizer and attendee addresses that other people wrote. OperationDataWrite
		// is exempt in ReturnsThirdPartyText, so all three are listed in
		// thirdPartyTextTools to keep the untrusted label.
		toolNameCalendarCreateEvent, "calendar_update_event", "calendar_cancel_event",
		// channel_send starts a message as the EA on a chat channel, so a person sees
		// it. It has four return paths and NONE of them carries third-party text, so
		// it is deliberately NOT in thirdPartyTextTools:
		//  1. the validation refusal, framework text;
		//  2. the not-approved refusal, a framework constant;
		//  3. the unknown or excluded channel refusal, which names channels from the
		//     operator's own config and the fixed channelSendExcluded table;
		//  4. the send failure, which is fixed text naming the platform and the
		//     idempotency key. The platform API's own error is NOT rendered: it
		//     carries the HTTP response body verbatim, so the sender logs it and
		//     the model never reads it. slackCallFailed takes the same position.
		// The tool never reads a message, so no path can return what another person
		// wrote. Add it to thirdPartyTextTools the day a read path is added.
		toolNameChannelSend,
		toolNameForgetMemory:
		return OperationDataWrite
	case "web_search", toolNameHTTPFetch, "fetch_url", "fetchurl", "ghola",
		toolNameBrowserNavigate, "browser_read_page", "browser_link_graph", "browser_screenshot",
		"browser_snapshot", "browser_take_screenshot",
		"browser_wait_for", "browser_tabs", "browser_switch_tab", "browser_console_messages",
		"browser_network_requests", "browser_get_source":
		// browser_switch_tab only changes which already-open tab is active so the agent can OBSERVE
		// it -- a read/observe operation, available on read-only surfaces. (browser_tabs lists them.)
		return OperationWebRead
	case toolNameBrowserClick, toolNameBrowserType, "browser_fill_form", "browser_press_key",
		"browser_select_option", "browser_hover", "browser_evaluate",
		"browser_run_code", "browser_drag", "browser_drop", "browser_file_upload",
		"browser_set_file_input", toolNameBrowserCloseTab:
		// Browser actuation mutates browser/page state, so it stays off read-only
		// surfaces and carries its own OperationWebActuate evidence class (KOP-83).
		return OperationWebActuate
	default:
		return OperationUnknown
	}
}

// CanonicalToolNameForSelectedSurface rewrites common model-facing tool aliases
// to the canonical tool that was actually selected for the current turn. The
// resolver does not broaden authority: an alias is accepted only when one of
// its canonical targets is already present on the selected surface.
func CanonicalToolNameForSelectedSurface(requested string, selected []string) (string, bool) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		return requested, false
	}
	for _, name := range selected {
		if strings.EqualFold(strings.TrimSpace(name), trimmed) {
			return trimmed, false
		}
	}
	// Bare MCP names: models reference MCP tools by their bare suffix
	// (browser_navigate) but they are selected under the namespaced name
	// (mcp__playwright__browser_navigate). Resolve to the unique match on the
	// surface; never guess when ambiguous across servers.
	if canonical := resolveToolNameBySuffix(trimmed, selected); canonical != "" && !strings.EqualFold(canonical, trimmed) {
		return canonical, true
	}
	for _, candidate := range toolNameAliases[strings.ToLower(trimmed)] {
		for _, selectedName := range selected {
			if strings.EqualFold(strings.TrimSpace(selectedName), candidate) {
				return strings.TrimSpace(selectedName), true
			}
		}
	}
	return trimmed, false
}

// CanonicalSourceReadToolForExpectedURL chooses a direct URL-fetching tool when
// a model asks a non-targeted source-read tool to satisfy an
// operator-specified source URL. This prevents search providers or ambient
// browser state from substituting for source inspection when a canonical fetch
// tool was already selected.
func CanonicalSourceReadToolForExpectedURL(requested string, selected []string, sourceURLs []string) (string, bool) {
	trimmed := strings.TrimSpace(requested)
	if len(sourceURLs) != 1 || OperationClassForName(trimmed) != OperationWebRead {
		return trimmed, false
	}
	if !strings.EqualFold(trimmed, "web_search") && sourceReadTargetKey(trimmed) != "" {
		return trimmed, false
	}
	for _, candidate := range []string{toolNameHTTPFetch, "fetch_url", "fetchurl", "ghola"} {
		for _, selectedName := range selected {
			if strings.EqualFold(strings.TrimSpace(selectedName), candidate) {
				return strings.TrimSpace(selectedName), true
			}
		}
	}
	return trimmed, false
}

var toolNameAliases = map[string][]string{
	"artifact_write": {"write_file", "obsidian_write", "edit_file"},
	"web_fetch":      {toolNameHTTPFetch, "fetch_url", "fetchurl"},
	// Email: models reach for the integration NAME (Proton Bridge) or a guessed
	// verb instead of the real read_inbox tool, then narrate the resulting
	// "tool not available" block as a capability denial (field bug: "check my
	// email" dead-ended on a hallucinated proton_bridge call).
	"proton_bridge": {toolNameReadInbox},
	"proton-bridge": {toolNameReadInbox},
	"check_email":   {toolNameReadInbox},
	"check_emails":  {toolNameReadInbox},
	"read_email":    {toolNameReadInbox},
	"read_emails":   {toolNameReadInbox},
	"get_email":     {toolNameReadInbox},
	"get_emails":    {toolNameReadInbox},
	"check_inbox":   {toolNameReadInbox},
}

// KnownRegisteredAlias maps a model-facing tool name (e.g. an integration NAME
// like "proton_bridge" for the read_inbox tool, or a guessed verb) to a real
// REGISTERED canonical tool — regardless of the current turn surface. It runs
// before surface enforcement so a hallucinated name is redirected to the real
// tool, which the catalog auto-hydrate then surfaces, instead of dead-ending on a
// bare "not on the surface" block. isRegistered reports whether a candidate exists
// in the tool registry; a requested name that is ALREADY a real tool is never
// re-aliased.
func KnownRegisteredAlias(requested string, isRegistered func(string) bool) (string, bool) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" || isRegistered == nil || isRegistered(trimmed) {
		return requested, false
	}
	for _, candidate := range toolNameAliases[strings.ToLower(trimmed)] {
		if isRegistered(candidate) {
			return candidate, true
		}
	}
	return requested, false
}

// ReplayClassForName returns whether a tool can be safely replayed inside the
// same turn after a prior success. This keeps replay protection centralized in
// the same semantics map that already owns tool-shaping policy.
// idempotentActuations are OperationExecution tools whose effect is IDEMPOTENT: running them again
// leaves the world in the same state, so they are ReplaySafe even though they actuate. Browser
// field-fills set a field to a value (however many times it runs, the field holds that one value), and
// re-filling after a stale-ref failure (the page changed, the model re-reads, then re-fills the now
// valid ref) is legitimate recovery, not replay-risky non-idempotent work. Replay protection is for
// submit/send/pay style effects (browser_click can submit, so it stays protected), not field fills.
var idempotentActuations = map[string]struct{}{
	toolNameBrowserType: {}, "browser_fill_form": {}, "browser_select_option": {}, "browser_set_file_input": {},
}

func ReplayClassForName(name string) ReplayClass {
	if _, ok := idempotentActuations[strings.ToLower(strings.TrimSpace(name))]; ok {
		return ReplaySafe
	}
	switch OperationClassForName(name) {
	case OperationInspection,
		OperationRuntimeContextRead,
		OperationArtifactRead,
		OperationWorkspaceInspect,
		OperationCapabilityInventory,
		OperationTaskInspection,
		OperationMemoryRead,
		OperationDataRead,
		OperationWebRead:
		return ReplaySafe
	case OperationArtifactWrite,
		OperationAuthorityWrite,
		OperationScheduling,
		OperationExecution,
		OperationWebActuate,
		OperationDelegation,
		OperationDataWrite:
		return ReplayProtected
	default:
		return ReplayUnknown
	}
}

func WritesPersistentArtifact(name string) bool {
	return OperationClassForName(name) == OperationArtifactWrite
}

func MutatesAuthorityLayer(name string) bool {
	return OperationClassForName(name) == OperationAuthorityWrite
}

func RequiresReplayProtection(name string) bool {
	return ReplayClassForName(name) == ReplayProtected
}

// RequiresReplayProtectionForCall refines RequiresReplayProtection using the
// call's arguments for multi-action tools whose read-only actions (such as
// cron list and cron history) must never be blocked as side-effecting replays (#241).
func RequiresReplayProtectionForCall(name, normalizedArgs string) bool {
	if !RequiresReplayProtection(name) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(name), "cron") {
		var args struct {
			Action     string `json:"action"`
			Subcommand string `json:"subcommand"`
		}
		if json.Unmarshal([]byte(normalizedArgs), &args) == nil {
			action := normalizeCronAction(args.Action, args.Subcommand)
			if action == cronActionList || action == cronActionHistory {
				return false
			}
		}
	}
	return true
}

type ReplayFingerprint struct {
	Key      string
	Resource string
}

// ReplayFingerprintForCall resolves the protected resource/effect identity for
// a tool call. The loop uses this instead of raw argument equality when
// deciding whether a successful side effect may be replayed inside the same
// turn.
func ReplayFingerprintForCall(name, normalizedArgs string) ReplayFingerprint {
	key, resource := replayFingerprintKeyForOperation(OperationClassForName(name), normalizedArgs, nil)
	if key == "" {
		key = strings.TrimSpace(strings.ToLower(name)) + ":" + canonicalArgumentShape(normalizedArgs)
	}
	return ReplayFingerprint{Key: key, Resource: resource}
}

// ReplayFingerprintForResult resolves the authoritative protected
// resource/effect identity after a successful tool execution. Typed artifact
// proof, when present, outranks call arguments.
func ReplayFingerprintForResult(name, normalizedArgs string, metadata json.RawMessage) ReplayFingerprint {
	if proof, ok := ParseArtifactProof(metadata); ok {
		path := strings.TrimSpace(strings.ToLower(proof.Path))
		if path != "" {
			hash := strings.TrimSpace(proof.ContentSHA256)
			if hash == "" {
				hash = artifactWriteContentHash(normalizedArgs)
			}
			key := string(OperationArtifactWrite) + ":" + path
			if hash != "" {
				key += ":" + hash
			}
			return ReplayFingerprint{Key: key, Resource: proof.Path}
		}
	}
	return ReplayFingerprintForCall(name, normalizedArgs)
}

func IsReadOnlyExploration(name string) bool {
	switch OperationClassForName(name) {
	case OperationInspection,
		OperationRuntimeContextRead,
		OperationArtifactRead,
		OperationWorkspaceInspect,
		OperationCapabilityInventory,
		OperationTaskInspection,
		OperationMemoryRead,
		OperationDataRead,
		OperationWebRead:
		return true
	default:
		return false
	}
}

func MakesExecutionProgress(name string) bool {
	switch OperationClassForName(name) {
	case OperationArtifactWrite,
		OperationAuthorityWrite,
		OperationScheduling,
		OperationExecution,
		OperationWebActuate,
		OperationDelegation,
		OperationDataWrite,
		OperationConfigWrite:
		return true
	default:
		return false
	}
}

func replayFingerprintKeyForOperation(op OperationClass, rawArgs string, metadata json.RawMessage) (string, string) {
	switch op {
	case OperationArtifactWrite:
		if proof, ok := ParseArtifactProof(metadata); ok {
			path := strings.TrimSpace(strings.ToLower(proof.Path))
			if path != "" {
				hash := strings.TrimSpace(proof.ContentSHA256)
				if hash == "" {
					hash = artifactWriteContentHash(rawArgs)
				}
				key := string(op) + ":" + path
				if hash != "" {
					key += ":" + hash
				}
				return key, proof.Path
			}
		}
		if path := firstSemanticResource(rawArgs, pathargs.FileAliases...); path != "" {
			key := string(op) + ":" + path
			if hash := artifactWriteContentHash(rawArgs); hash != "" {
				key += ":" + hash
			}
			return key, path
		}
	case OperationAuthorityWrite:
		if resource := firstSemanticResource(rawArgs, "key", "name", "target", "target_id", "id"); resource != "" {
			return string(op) + ":" + resource, resource
		}
	}
	return "", ""
}

func firstSemanticResource(rawArgs string, keys ...string) string {
	parsed := parseJSONMap(rawArgs)
	if len(parsed) == 0 {
		return ""
	}
	for _, key := range keys {
		value, ok := parsed[key]
		if !ok {
			continue
		}
		if text := strings.TrimSpace(toStringValue(value)); text != "" {
			return strings.ToLower(text)
		}
	}
	return ""
}

func parseJSONMap(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil
	}
	return decoded
}

func toStringValue(v any) string {
	switch value := v.(type) {
	case string:
		return value
	default:
		buf, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return string(buf)
	}
}

func canonicalArgumentShape(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return strings.ToLower(raw)
	}
	buf, err := json.Marshal(decoded)
	if err != nil {
		return strings.ToLower(raw)
	}
	return strings.ToLower(string(buf))
}

// artifactWriteContentHash hashes the content payload of a file-writing tool
// call so rewriting the same path with different content produces a distinct
// replay key while repeating the exact same write stays suppressed (#253).
func artifactWriteContentHash(rawArgs string) string {
	parsed := parseJSONMap(rawArgs)
	if len(parsed) == 0 {
		return ""
	}
	for _, key := range []string{"content", "text", "body"} {
		if v, ok := parsed[key]; ok {
			return sha256Hex(toStringValue(v))
		}
	}
	if oldStr, ok := parsed["old_string"]; ok {
		return sha256Hex(toStringValue(oldStr) + "\x00" + toStringValue(parsed["new_string"]))
	}
	if oldText, ok := parsed["old_text"]; ok {
		return sha256Hex(toStringValue(oldText) + "\x00" + toStringValue(parsed["new_text"]))
	}
	return ""
}
