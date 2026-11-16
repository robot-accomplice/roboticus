package tools

import (
	"encoding/json"
	"strings"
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
	// data store (e.g. query_table). Treated as read-only exploration for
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
	case "get_channel_health", "read_inbox", "recommend_local_model",
		"search_mail", "read_mail", "list_mail_folders":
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
		// DescribesAgentItself -- which is how "No tools match \"sum\". Try a broader
		// query" was joined into a user's answer to "What is 2+2? One word."
		"request_tools", "get_tool_list":
		return OperationCapabilityInventory
	case "recall_memory", "get_memory_stats",
		"query_knowledge_graph", "find_workflow",
		"search_kopos_product_knowledge":
		return OperationMemoryRead
	case "compose-subagent", "orchestrate-subagents", "retry-task":
		return OperationDelegation
	case "bash", "echo":
		return OperationExecution
	case "query_table":
		return OperationDataRead
	case "create_table", "insert_row", "alter_table", "drop_table",
		// move_mail and archive_mail change where the operator finds mail;
		// send_email writes a message that cannot be taken back; draft_email
		// writes a message into the operator's mailbox.
		"move_mail", "archive_mail", "send_email", "draft_email":
		return OperationDataWrite
	case "web_search", "http_fetch", "fetch_url", "fetchurl", "ghola",
		"browser_navigate", "browser_read_page", "browser_screenshot",
		"browser_snapshot", "browser_take_screenshot",
		"browser_wait_for", "browser_tabs", "browser_switch_tab", "browser_console_messages",
		"browser_network_requests", "browser_get_source":
		// browser_switch_tab only changes which already-open tab is active so the agent can OBSERVE
		// it -- a read/observe operation, available on read-only surfaces. (browser_tabs lists them.)
		return OperationWebRead
	case "browser_click", "browser_type", "browser_fill_form", "browser_press_key",
		"browser_select_option", "browser_hover", "browser_evaluate",
		"browser_run_code", "browser_drag", "browser_drop", "browser_file_upload",
		"browser_close_tab":
		// browser_close_tab mutates browser state (destroys a tab), so it is execution-tier and off
		// read-only surfaces -- previously it (and browser_switch_tab) fell through to
		// OperationUnknown and was dropped from EVERY read-only surface silently.
		return OperationExecution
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
	for _, candidate := range []string{"http_fetch", "fetch_url", "fetchurl", "ghola"} {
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
	"web_fetch":      {"http_fetch", "fetch_url", "fetchurl"},
	// Email: models reach for the integration NAME (Proton Bridge) or a guessed
	// verb instead of the real read_inbox tool, then narrate the resulting
	// "tool not available" block as a capability denial (field bug: "check my
	// email" dead-ended on a hallucinated proton_bridge call).
	"proton_bridge": {"read_inbox"},
	"proton-bridge": {"read_inbox"},
	"check_email":   {"read_inbox"},
	"check_emails":  {"read_inbox"},
	"read_email":    {"read_inbox"},
	"read_emails":   {"read_inbox"},
	"get_email":     {"read_inbox"},
	"get_emails":    {"read_inbox"},
	"check_inbox":   {"read_inbox"},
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
	"browser_type": {}, "browser_fill_form": {}, "browser_select_option": {}, "browser_set_file_input": {},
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
			key := string(OperationArtifactWrite) + ":" + path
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
				return string(op) + ":" + path, proof.Path
			}
		}
		if path := firstSemanticResource(rawArgs, "path", "file", "file_path", "target", "target_path", "note_path"); path != "" {
			return string(op) + ":" + path, path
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

// resolveToolNameBySuffix resolves a bare/short tool name to a single fully
// qualified candidate. MCP tools are registered namespaced (mcp__server__tool),
// but models routinely reference them by the bare suffix (e.g. browser_navigate).
// Returns the exact match when present, otherwise the unique candidate ending in
// "__<name>"; returns "" when there is no match or more than one (ambiguous —
// callers must never guess which server's tool the model meant).
func resolveToolNameBySuffix(name string, candidates []string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	suffix := "__" + name
	var match string
	n := 0
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == name {
			return c
		}
		if strings.HasSuffix(c, suffix) {
			match = c
			n++
		}
	}
	if n == 1 {
		return match
	}
	return ""
}

// DescribesAgentItself reports whether a tool's output describes the AGENT'S OWN MACHINERY rather
// than the world the user asked about.
//
// It exists for one narrow but load-bearing purpose: deciding what may be shown to a user as an
// answer when the model produced none. Such output is legitimate and necessary AS INPUT TO THE
// MODEL -- "Not in the catalog: playwright_mcp. Check the tool catalog for exact names." is how the
// loop tells the model to pick a different tool, and a memory recall is how it grounds itself. It
// is never an answer to a user's question, because it is not about their question.
//
// Measured 2026-08-02, baseline-primary soak, web_capability_truth: a turn asked to open
// example.com returned, as its user-visible reply, that catalog instruction concatenated with three
// recalled cron-job memories. The turn had made 58 tool calls over 30 attempts and ended degraded
// with no answer, and the finalize fallback joined its last tool results into prose. Both filters
// then in place passed the text -- it is readable, and it is not a serialized payload -- because
// they ask whether output LOOKS like prose, and this output does. The missing question was whose
// voice it is in.
//
// Keyed on the operation class rather than on phrases in the text, so a new introspective tool is
// covered by classifying it (which it needs anyway) instead of by anyone remembering to add its
// wording to a list of strings to suppress.
//
// Memory reads are deliberately NOT included, though the same soak turn leaked those too. Their
// output is an envelope wrapped around genuine content: "recall_memory found 3 stored value(s)" is
// the subsystem narrating itself, but the values under it can be exactly what was asked for -- a
// deadline-bail turn recalling "Your mentor is Dr. Priya Venkataraman" must still answer with it.
// Suppressing the whole tool would trade a leak for a silence. The envelope is stripped instead,
// by StripMemoryRecallEnvelope, which lives next to the code that writes it.
func DescribesAgentItself(toolName string) bool {
	if OperationClassForName(toolName) == OperationCapabilityInventory {
		return true
	}
	// get_memory_stats is classed OperationMemoryRead beside recall_memory, but the two differ in
	// exactly the way that matters here: recall_memory returns remembered CONTENT, while this
	// returns counts about the memory subsystem. "memory: 3 entries, 0 pending" answers no
	// question a user asked.
	//
	// Named here rather than reclassified. Four subsystems key on OperationMemoryRead -- the
	// weak-model floor guard, behavioural deferral evidence, tool selection and policy priority --
	// and moving this tool between classes would silently change all of them to fix a finalize
	// bug. The class is right for what it is used for; this predicate simply needs a finer cut.
	return toolName == "get_memory_stats"
}
