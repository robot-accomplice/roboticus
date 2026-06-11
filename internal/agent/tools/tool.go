package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// Tool is the interface every agent tool must implement.
type Tool interface {
	Name() string
	Description() string
	Risk() RiskLevel
	ParameterSchema() json.RawMessage
	Execute(ctx context.Context, params string, tctx *Context) (*Result, error)
}

// ExecutableBackedTool marks an optional model-visible tool that depends on a
// host executable. Registries use this contract to prove availability before
// advertising the tool to the model.
type ExecutableBackedTool interface {
	Tool
	ResolveExecutable() (string, error)
	WithResolvedExecutable(path string) Tool
}

// RiskLevel classifies how dangerous a tool invocation is.
type RiskLevel int

const (
	RiskSafe      RiskLevel = iota // No side effects
	RiskCaution                    // Reads data, may expose information
	RiskDangerous                  // Writes data, executes code
	RiskForbidden                  // Never allowed without explicit creator override
)

func (r RiskLevel) String() string {
	switch r {
	case RiskSafe:
		return "safe"
	case RiskCaution:
		return "caution"
	case RiskDangerous:
		return "dangerous"
	case RiskForbidden:
		return "forbidden"
	default:
		return "unknown"
	}
}

// Context provides runtime information to tool execution.
type Context struct {
	SessionID              string
	AgentID                string
	AgentName              string
	Workspace              string
	PathAnchor             string // optional per-turn anchor for relative read/inspection paths
	DestinationRoot        string // optional per-turn root for artifact authoring destinations
	ExpectedArtifactPaths  []string
	ExpectedSourceURLs     []string
	AllowedPaths           []string
	Channel                string
	RecipientID            string
	ProtectedReadOnlyPaths []string
	Store                  *db.Store          // database access; may be nil in tests
	FS                     FileSystem         // file operations; nil defaults to OSFileSystem
	Runner                 core.ProcessRunner // subprocess execution; nil defaults to OSProcessRunner

	// MemoryBudgets holds configured budget percentages per tier (e.g., "working" -> 30).
	MemoryBudgets map[string]float64

	// RequestTools hydrates catalog tools into the live per-turn surface. Set by
	// the ReAct loop (closes over session + registry + embedder). Returns the
	// names actually loaded and any unknown names. Nil when hydration is not
	// wired (tests, non-loop callers) — request_tools degrades gracefully.
	RequestTools func(names []string) (loaded []string, unknown []string)
}

// NormalizeSourceReadArguments completes missing source-read targets from the
// current turn's explicit operator-provided URL. This is intentionally narrow:
// it only fires for selected web-read tools, only when exactly one source URL is
// present, and only when the model omitted the tool's target argument.
func (c *Context) NormalizeSourceReadArguments(toolName, args string) (string, bool) {
	if c == nil || OperationClassForName(toolName) != OperationWebRead || len(c.ExpectedSourceURLs) != 1 {
		return args, false
	}
	targetKey := sourceReadTargetKey(toolName)
	if targetKey == "" {
		return args, false
	}
	fields := map[string]json.RawMessage{}
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &fields); err != nil {
			return args, false
		}
	}
	if existing, ok := fields[targetKey]; ok {
		var value string
		if err := json.Unmarshal(existing, &value); err != nil || strings.TrimSpace(value) != "" {
			return args, false
		}
	}
	encodedURL, err := json.Marshal(strings.TrimSpace(c.ExpectedSourceURLs[0]))
	if err != nil {
		return args, false
	}
	fields[targetKey] = encodedURL
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encoded), true
}

// NormalizeArtifactWriteArguments repairs a common malformed model payload for
// artifact writes: {"path.md":"content"} and string-array content payloads.
// The repair is allowed only for persistent artifact write tools and uses the
// current turn's single expected destination path when present so model-added
// absolute paths or typos do not override the operator's requested destination.
func (c *Context) NormalizeArtifactWriteArguments(toolName, args string) (string, bool) {
	if c == nil || !WritesPersistentArtifact(toolName) || strings.TrimSpace(args) == "" {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	if len(fields) == 1 {
		if _, ok := fields["path"]; ok {
			goto normalizeFields
		}
		if _, ok := fields["content"]; ok {
			goto normalizeFields
		}
		for key, raw := range fields {
			pathKey := strings.TrimSpace(key)
			if pathKey == "" || !artifactLikePathKey(pathKey) {
				return args, false
			}
			content, ok := normalizeArtifactContentRaw(raw)
			if !ok || strings.TrimSpace(content) == "" {
				return args, false
			}
			targetPath := pathKey
			if len(c.ExpectedArtifactPaths) == 1 && strings.TrimSpace(c.ExpectedArtifactPaths[0]) != "" {
				targetPath = strings.TrimSpace(c.ExpectedArtifactPaths[0])
			}
			normalized := map[string]string{
				"path":    targetPath,
				"content": content,
			}
			encoded, err := json.Marshal(normalized)
			if err != nil {
				return args, false
			}
			return string(encoded), true
		}
	}

normalizeFields:
	rawContent, ok := fields["content"]
	if !ok {
		return args, false
	}
	content, ok := normalizeArtifactContentRaw(rawContent)
	if !ok || strings.TrimSpace(content) == "" {
		return args, false
	}
	changed := false
	if string(rawContent) != strconv.Quote(content) {
		encodedContent, err := json.Marshal(content)
		if err != nil {
			return args, false
		}
		fields["content"] = encodedContent
		changed = true
	}
	if !artifactWriteArgsHavePath(fields) && len(c.ExpectedArtifactPaths) == 1 && strings.TrimSpace(c.ExpectedArtifactPaths[0]) != "" {
		encodedPath, err := json.Marshal(strings.TrimSpace(c.ExpectedArtifactPaths[0]))
		if err != nil {
			return args, false
		}
		fields["path"] = encodedPath
		changed = true
	}
	if !changed {
		return args, false
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encoded), true
}

func artifactWriteArgsHavePath(fields map[string]json.RawMessage) bool {
	for _, key := range []string{"path", "file_path", "file", "target_path"} {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func normalizeArtifactContentRaw(raw json.RawMessage) (string, bool) {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, true
	}
	var values []any
	if err := json.Unmarshal(raw, &values); err != nil {
		return "", false
	}
	parts := flattenArtifactContentValues(values)
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "\n"), true
}

func flattenArtifactContentValues(values []any) []string {
	var parts []string
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				parts = append(parts, typed)
			}
		case []any:
			parts = append(parts, flattenArtifactContentValues(typed)...)
		}
	}
	return parts
}

func artifactLikePathKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.HasSuffix(lower, ".md") ||
		strings.HasSuffix(lower, ".markdown") ||
		strings.HasSuffix(lower, ".txt") ||
		strings.HasSuffix(lower, ".json") ||
		strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml") ||
		strings.HasSuffix(lower, ".toml")
}

func sourceReadTargetKey(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "http_fetch", "fetch_url", "fetchurl", "ghola", "browser_navigate", "browser_get_source":
		return "url"
	case "web_search":
		return "query"
	default:
		return ""
	}
}

// ResolveReadPath resolves read/inspection paths. Relative paths normally
// anchor to Workspace, but focused inspection turns may supply PathAnchor so
// follow-up paths such as "docs/" stay under the resolved project/root target.
func (c *Context) ResolveReadPath(path string) (string, error) {
	if c == nil {
		return "", fmt.Errorf("tool context is required")
	}
	root := c.Workspace
	if normalized, ok := c.normalizeAllowedPathAlias(path); ok {
		path = normalized
	}
	if c.PathAnchor != "" && !filepath.IsAbs(path) {
		root = c.PathAnchor
		path = normalizeAnchoredRelativePath(c.PathAnchor, path)
	}
	return ResolvePath(path, root, &ToolSandboxSnapshot{AllowedPaths: c.AllowedPaths})
}

// NormalizeAllowedFilesystemPathAliases canonicalizes operator-facing path
// shorthand before policy evaluation. It does not grant authority: aliases are
// rewritten only when their expanded absolute path is already covered by the
// workspace, active inspection root, or configured allowed_paths.
func (c *Context) NormalizeAllowedFilesystemPathAliases(toolName, args string) (string, bool) {
	if c == nil || !toolAcceptsFilesystemPathAlias(toolName) || strings.TrimSpace(args) == "" {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	changed := false
	for _, key := range filesystemPathAliasKeys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			continue
		}
		normalized, ok := c.normalizeAllowedPathAlias(value)
		if !ok {
			normalized, ok = c.normalizeExpectedArtifactPath(value)
		}
		if !ok || normalized == value {
			continue
		}
		encoded, err := json.Marshal(normalized)
		if err != nil {
			continue
		}
		fields[key] = encoded
		changed = true
	}
	if !changed {
		return args, false
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encoded), true
}

var filesystemPathAliasKeys = []string{"path", "root", "file", "filepath", "filename", "directory", "dir"}

func toolAcceptsFilesystemPathAlias(toolName string) bool {
	switch toolName {
	case "read_file", "write_file", "edit_file", "list_directory", "search_files", "glob_files", "inventory_projects":
		return true
	default:
		return false
	}
}

func (c *Context) normalizeAllowedPathAlias(path string) (string, bool) {
	trimmed := strings.TrimSpace(path)
	if !strings.HasPrefix(trimmed, "~") {
		return path, false
	}
	expanded, ok := expandHomePath(trimmed)
	if !ok || !c.pathAllowedForFilesystemAlias(expanded) {
		return path, false
	}
	return filepath.Clean(expanded), true
}

func (c *Context) normalizeExpectedArtifactPath(path string) (string, bool) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || !isFilesystemLeadingArtifactAlias(trimmed) {
		return path, false
	}
	withoutLeadingSeparator := strings.TrimLeft(filepath.Clean(filepath.FromSlash(trimmed)), `/\`)
	if withoutLeadingSeparator == "" {
		return path, false
	}
	for _, expected := range c.ExpectedArtifactPaths {
		expected = strings.TrimSpace(expected)
		if expected == "" || filepath.IsAbs(expected) {
			continue
		}
		expectedClean := filepath.Clean(filepath.FromSlash(expected))
		if strings.EqualFold(expectedClean, withoutLeadingSeparator) {
			return filepath.ToSlash(expectedClean), true
		}
	}
	return path, false
}

func isFilesystemLeadingArtifactAlias(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	return strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`)
}

func (c *Context) pathAllowedForFilesystemAlias(path string) bool {
	if c == nil {
		return false
	}
	if c.PathAnchor != "" && pathWithinRoot(path, c.PathAnchor) {
		return true
	}
	if c.Workspace != "" && pathWithinRoot(path, c.Workspace) {
		return true
	}
	for _, allowed := range c.AllowedPaths {
		if pathWithinRoot(path, allowed) {
			return true
		}
	}
	return false
}

func expandHomePath(path string) (string, bool) {
	clean := strings.TrimSpace(path)
	if !strings.HasPrefix(clean, "~") {
		return clean, true
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", false
	}
	if clean == "~" {
		return filepath.Clean(home), true
	}
	if strings.HasPrefix(clean, "~/") {
		return filepath.Clean(filepath.Join(home, strings.TrimPrefix(clean, "~/"))), true
	}
	return "", false
}

func pathWithinRoot(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if path == "" || root == "" {
		return false
	}
	if strings.EqualFold(path, root) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(path), strings.ToLower(root)+string(filepath.Separator))
}

func normalizeAnchoredRelativePath(anchor, path string) string {
	if strings.TrimSpace(anchor) == "" || strings.TrimSpace(path) == "" || filepath.IsAbs(path) {
		return path
	}
	anchorParts := pathParts(anchor)
	relParts := pathParts(path)
	if len(anchorParts) == 0 || len(relParts) == 0 {
		return path
	}
	maxSuffix := len(anchorParts)
	if len(relParts) < maxSuffix {
		maxSuffix = len(relParts)
	}
	for suffixLen := maxSuffix; suffixLen > 0; suffixLen-- {
		if !samePathParts(anchorParts[len(anchorParts)-suffixLen:], relParts[:suffixLen]) {
			continue
		}
		remaining := relParts[suffixLen:]
		if len(remaining) == 0 {
			return "."
		}
		return filepath.Join(remaining...)
	}
	return path
}

func pathParts(path string) []string {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(path)))
	volume := filepath.VolumeName(cleaned)
	if volume != "" {
		cleaned = strings.TrimPrefix(cleaned, volume)
	}
	cleaned = strings.Trim(cleaned, string(filepath.Separator))
	if cleaned == "" || cleaned == "." {
		return nil
	}
	parts := strings.Split(cleaned, string(filepath.Separator))
	out := parts[:0]
	for _, part := range parts {
		if part != "" && part != "." {
			out = append(out, part)
		}
	}
	return out
}

func samePathParts(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// GetFS returns the filesystem, defaulting to real OS operations.
func (c *Context) GetFS() FileSystem {
	if c.FS != nil {
		return c.FS
	}
	return OSFileSystem{}
}

// GetRunner returns the process runner, defaulting to real OS execution.
func (c *Context) GetRunner() core.ProcessRunner {
	if c.Runner != nil {
		return c.Runner
	}
	return core.OSProcessRunner{}
}

// Result holds the output of a tool execution.
type Result struct {
	Output   string
	Metadata json.RawMessage // optional structured data
	Source   string          // "builtin", "plugin", "mcp" — for flight recorder
}
