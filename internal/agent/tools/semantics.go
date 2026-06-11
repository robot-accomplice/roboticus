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
	case "obsidian_write", "write_file", "edit_file":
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
	case "get_channel_health":
		return OperationInspection
	case "task-status", "list-open-tasks", "get_subagent_status":
		return OperationTaskInspection
	case "list-subagent-roster", "list-available-skills",
		"introspect", "introspection",
		"compose-skill":
		return OperationCapabilityInventory
	case "recall_memory", "get_memory_stats",
		"query_knowledge_graph", "find_workflow":
		return OperationMemoryRead
	case "compose-subagent", "orchestrate-subagents", "retry-task":
		return OperationDelegation
	case "bash", "echo":
		return OperationExecution
	case "query_table":
		return OperationDataRead
	case "create_table", "insert_row", "alter_table", "drop_table":
		return OperationDataWrite
	case "web_search", "http_fetch", "fetch_url", "fetchurl", "ghola",
		"browser_navigate", "browser_snapshot", "browser_take_screenshot",
		"browser_wait_for", "browser_tabs", "browser_console_messages",
		"browser_network_requests", "browser_get_source":
		return OperationWebRead
	case "browser_click", "browser_type", "browser_fill_form", "browser_press_key",
		"browser_select_option", "browser_hover", "browser_evaluate",
		"browser_run_code", "browser_drag", "browser_drop", "browser_file_upload":
		return OperationExecution
	default:
		return OperationUnknown
	}
}

// WebReadOutputHasOnlyTransportStatus reports whether a web-read tool result
// contains only transport metadata such as URL/status lines. Such output proves
// that a request reached an endpoint, but it is not source evidence about the
// user's requested current-info question.
func WebReadOutputHasOnlyTransportStatus(output string) bool {
	sawLine := false
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "-*# \t"))
		if trimmed == "" {
			continue
		}
		sawLine = true
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "url:") ||
			strings.HasPrefix(lower, "page url:") ||
			strings.HasPrefix(lower, "source url:") ||
			strings.HasPrefix(lower, "status:") ||
			WebReadTransportMetadataLine(lower) ||
			webReadTransportStatusLine(lower) {
			continue
		}
		return false
	}
	return sawLine
}

// WebReadTransportMetadataLine reports whether a line is HTTP/browser transport
// metadata rather than user-requested source content. Keep this connector-neutral:
// web tools, guards, and recovery paths should all agree on what is not evidence.
func WebReadTransportMetadataLine(lower string) bool {
	key, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(lower)), ":")
	if !ok {
		return false
	}
	switch strings.TrimSpace(key) {
	case "accept-ch", "accept-ranges", "access-control-allow-credentials",
		"access-control-allow-headers", "access-control-allow-methods",
		"access-control-allow-origin", "access-control-expose-headers", "age",
		"alt-svc", "cache-control", "clear-site-data", "connection",
		"content-encoding", "content-length", "content-security-policy",
		"content-type", "cross-origin-embedder-policy", "cross-origin-opener-policy",
		"cross-origin-resource-policy", "date", "etag", "expires", "last-modified",
		"location", "nel", "permissions-policy", "pragma", "referrer-policy",
		"report-to", "server", "set-cookie", "strict-transport-security",
		"transfer-encoding", "vary", "via", "x-cache", "x-content-type-options",
		"x-frame-options", "x-request-id", "x-xss-protection",
		// Standard single-token response headers: the hyphen-grammar fallback
		// below cannot catch these, and one of them leaking proved costly —
		// Cloudflare fronting example.com added "Allow: GET, HEAD", which
		// escaped both lists and was projected verbatim as the final answer of
		// a web-read turn (caught by the 2026-06-10 behavior soak).
		"allow", "digest", "link", "refresh", "sourcemap", "status",
		"trailer", "upgrade", "warning":
		return true
	default:
		// An allow-list can't enumerate every vendor/standard response header
		// (cf-*, x-*, alternate-protocol, strict-transport-security, fly-*, ...).
		// Recognize HTTP-header grammar generically: a single hyphenated token
		// key is a response header, i.e. transport metadata, not value-bearing
		// source content. Biasing header-shaped lines toward metadata is the
		// safe direction — a raw header must never be templated into a
		// fabricated "Source evidence" answer.
		return looksLikeHTTPHeaderKey(strings.TrimSpace(key))
	}
}

// looksLikeHTTPHeaderKey reports whether key matches HTTP response-header
// grammar: a single hyphenated token of header-name-legal characters
// (lowercase letters, digits, hyphen) with no spaces. key is expected to be
// already lowercased. A non-hyphenated label (e.g. "price") is treated as
// content, so genuine "Label: value" source lines are preserved.
func looksLikeHTTPHeaderKey(key string) bool {
	if key == "" || !strings.Contains(key, "-") {
		return false
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

func webReadTransportStatusLine(lower string) bool {
	if strings.HasPrefix(lower, "http/") {
		return true
	}
	if strings.HasPrefix(lower, "http ") {
		fields := strings.Fields(lower)
		if len(fields) >= 2 {
			switch fields[1] {
			case "200", "204", "301", "302", "304", "400", "401", "403", "404", "429", "500", "502", "503", "504":
				return true
			}
		}
	}
	if !strings.Contains(lower, "http/1.") &&
		!strings.Contains(lower, "http/2") &&
		!strings.Contains(lower, "http/3") {
		return false
	}
	return strings.Contains(lower, " 200 ") ||
		strings.Contains(lower, " 204 ") ||
		strings.Contains(lower, " 301 ") ||
		strings.Contains(lower, " 302 ") ||
		strings.Contains(lower, " ok") ||
		strings.Contains(lower, " moved") ||
		strings.Contains(lower, " found")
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
}

// ReplayClassForName returns whether a tool can be safely replayed inside the
// same turn after a prior success. This keeps replay protection centralized in
// the same semantics map that already owns tool-shaping policy.
func ReplayClassForName(name string) ReplayClass {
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

func ReadsRuntimeContext(name string) bool {
	return OperationClassForName(name) == OperationRuntimeContextRead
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
		OperationDataWrite:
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
