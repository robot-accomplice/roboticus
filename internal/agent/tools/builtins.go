package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	pathmatch "path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"roboticus/internal/core"
)

var errGlobLimitReached = errors.New("glob result limit reached")

const maxRecursiveGlobVisitedEntries = 5000

// --- Echo Tool ---

// EchoTool echoes input back (for testing/debug).
type EchoTool struct{}

func (t *EchoTool) Name() string { return "echo" }
func (t *EchoTool) Description() string {
	return "Echo the input message back as output. Useful for testing."
}
func (t *EchoTool) Risk() RiskLevel { return RiskSafe }
func (t *EchoTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"message":{"type":"string","description":"Message to echo"}},"required":["message"]}`)
}
func (t *EchoTool) Execute(_ context.Context, params string, _ *Context) (*Result, error) {
	var args struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	return &Result{Output: args.Message}, nil
}

// --- Read File Tool ---

// ReadFileTool reads a text file from the workspace.
type ReadFileTool struct{}

func (t *ReadFileTool) Name() string { return "read_file" }
func (t *ReadFileTool) Description() string {
	return "Read a UTF-8 text file from the workspace or from an absolute path inside allowed_paths (max 1MB)."
}
func (t *ReadFileTool) Risk() RiskLevel { return RiskCaution }
func (t *ReadFileTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed path"}},"required":["path"]}`)
}
func (t *ReadFileTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	data, err := tctx.GetFS().ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	const maxBytes = 1 << 20 // 1MB
	if len(data) > maxBytes {
		return nil, fmt.Errorf("file exceeds 1MB limit (%d bytes)", len(data))
	}

	proof := NewArtifactReadProof("workspace_file", args.Path, string(data))
	return &Result{Output: string(data), Metadata: proof.Metadata()}, nil
}

func rejectProtectedSourceArtifactWrite(path string, tctx *Context) error {
	if tctx == nil || len(tctx.ProtectedReadOnlyPaths) == 0 {
		return nil
	}
	key := strings.TrimSpace(strings.ToLower(path))
	if key == "" {
		return nil
	}
	for _, protected := range tctx.ProtectedReadOnlyPaths {
		if strings.TrimSpace(strings.ToLower(protected)) == key {
			return fmt.Errorf("refusing to overwrite prompt-declared source artifact %q; use a read tool instead", path)
		}
	}
	return nil
}

// --- Write File Tool ---

// WriteFileTool writes content to a workspace file.
type WriteFileTool struct{}

func (t *WriteFileTool) Name() string { return "write_file" }
func (t *WriteFileTool) Description() string {
	return "Write text content to a workspace-relative file or to an absolute path inside allowed_paths. Creates parent directories if needed."
}
func (t *WriteFileTool) Risk() RiskLevel { return RiskCaution }
func (t *WriteFileTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed path"},"content":{"type":"string","description":"Content to write"},"append":{"type":"boolean","description":"Append instead of overwrite","default":false}},"required":["path","content"]}`)
}
func (t *WriteFileTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path       string `json:"path"`
		FilePath   string `json:"file_path"`
		File       string `json:"file"`
		TargetPath string `json:"target_path"`
		Content    string `json:"content"`
		Text       string `json:"text"`
		Markdown   string `json:"markdown"`
		NewText    string `json:"new_text"`
		Append     bool   `json:"append"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	args.Path = firstNonEmpty(args.Path, args.FilePath, args.File, args.TargetPath)
	args.Content = firstNonEmpty(args.Content, args.Text, args.Markdown, args.NewText)
	if strings.TrimSpace(args.Path) == "" {
		return nil, fmt.Errorf("path is required")
	}
	if err := rejectProtectedSourceArtifactWrite(args.Path, tctx); err != nil {
		return nil, err
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	if err := tctx.GetFS().MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create directories: %w", err)
	}

	flag := os.O_WRONLY | os.O_CREATE
	if args.Append {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}

	f, err := tctx.GetFS().OpenFile(resolved, flag, 0o644)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer func() { _ = f.Close() }()

	if _, err := f.WriteString(args.Content); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}

	proof := NewArtifactProof("workspace_file", args.Path, args.Content, args.Append).WithResolvedPath(resolved)
	return &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}, nil
}

// --- Obsidian Write Tool ---

// ObsidianWriteTool writes Markdown notes into an allowed Obsidian vault. The
// configured vault is only the default root; explicit operator-supplied vault
// roots are validated through the same workspace/allowed_paths sandbox as
// generic file tools.
type ObsidianWriteTool struct {
	VaultPath string
}

func (t *ObsidianWriteTool) Name() string { return "obsidian_write" }
func (t *ObsidianWriteTool) Description() string {
	return "Create or update a Markdown note in the current resolved destination root, configured Obsidian vault, or explicit allowed vault_path."
}
func (t *ObsidianWriteTool) Risk() RiskLevel { return RiskCaution }
func (t *ObsidianWriteTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Vault-relative note path or note title"},"content":{"type":"string","description":"Markdown content to write"},"append":{"type":"boolean","description":"Append instead of overwrite","default":false},"vault_path":{"type":"string","description":"Optional absolute allowed vault root. Omit to use the configured default vault."}},"required":["path","content"]}`)
}
func (t *ObsidianWriteTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path      string `json:"path"`
		Content   string `json:"content"`
		Append    bool   `json:"append"`
		VaultPath string `json:"vault_path"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if strings.TrimSpace(args.Path) == "" {
		return nil, fmt.Errorf("path is required")
	}

	vaultRoot, err := t.resolveVaultRoot(args.VaultPath, tctx)
	if err != nil {
		return nil, err
	}

	relPath := strings.TrimSpace(args.Path)
	relPath = strings.TrimPrefix(relPath, "/")
	if filepath.Ext(relPath) == "" {
		relPath += ".md"
	}
	if err := rejectProtectedSourceArtifactWrite(relPath, tctx); err != nil {
		return nil, err
	}

	resolved, err := resolvePath(vaultRoot, filepath.Join(vaultRoot, relPath), tctx.AllowedPaths)
	if err != nil {
		return nil, err
	}

	if int64(len(args.Content)) > core.MaxObsidianNoteBytes {
		return nil, fmt.Errorf("note exceeds maximum size of %d bytes", core.MaxObsidianNoteBytes)
	}

	if err := tctx.GetFS().MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create directories: %w", err)
	}

	flag := os.O_WRONLY | os.O_CREATE
	if args.Append {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}

	f, err := tctx.GetFS().OpenFile(resolved, flag, 0o644)
	if err != nil {
		return nil, fmt.Errorf("failed to open note: %w", err)
	}
	defer func() { _ = f.Close() }()

	if _, err := f.WriteString(args.Content); err != nil {
		return nil, fmt.Errorf("failed to write note: %w", err)
	}

	proof := NewArtifactProof("obsidian_note", relPath, args.Content, args.Append).WithResolvedPath(resolved)
	return &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}, nil
}

func (t *ObsidianWriteTool) resolveVaultRoot(explicitRoot string, tctx *Context) (string, error) {
	if strings.TrimSpace(explicitRoot) == "" {
		if tctx != nil && strings.TrimSpace(tctx.DestinationRoot) != "" {
			root := filepath.Clean(tctx.DestinationRoot)
			resolved, err := resolvePath(tctx.Workspace, root, tctx.AllowedPaths)
			if err != nil {
				return "", fmt.Errorf("destination root is not writable: %w", err)
			}
			return resolved, nil
		}
		if strings.TrimSpace(t.VaultPath) == "" {
			return "", fmt.Errorf("obsidian vault is not configured; provide vault_path for an explicit allowed vault root")
		}
		return filepath.Clean(t.VaultPath), nil
	}
	if tctx == nil {
		return "", fmt.Errorf("tool context is required")
	}
	root := filepath.Clean(strings.TrimSpace(explicitRoot))
	if strings.TrimSpace(t.VaultPath) != "" && strings.EqualFold(root, filepath.Clean(t.VaultPath)) {
		return filepath.Clean(t.VaultPath), nil
	}
	resolved, err := resolvePath(tctx.Workspace, root, tctx.AllowedPaths)
	if err != nil {
		return "", fmt.Errorf("vault_path must be an explicit allowed absolute path: %w", err)
	}
	return resolved, nil
}

// --- Edit File Tool ---

// EditFileTool replaces text in an existing file.
type EditFileTool struct{}

func (t *EditFileTool) Name() string { return "edit_file" }
func (t *EditFileTool) Description() string {
	return "Replace text in an existing workspace-relative file or in a file at an absolute path inside allowed_paths."
}
func (t *EditFileTool) Risk() RiskLevel { return RiskCaution }
func (t *EditFileTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed path"},"old_text":{"type":"string","description":"Text to find"},"new_text":{"type":"string","description":"Replacement text"},"replace_all":{"type":"boolean","default":false}},"required":["path","old_text","new_text"]}`)
}
func (t *EditFileTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path       string `json:"path"`
		FilePath   string `json:"file_path"`
		File       string `json:"file"`
		TargetPath string `json:"target_path"`
		OldText    string `json:"old_text"`
		NewText    string `json:"new_text"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	args.Path = firstNonEmpty(args.Path, args.FilePath, args.File, args.TargetPath)
	if strings.TrimSpace(args.Path) == "" {
		return nil, fmt.Errorf("path is required")
	}
	if args.OldText == "" {
		return nil, fmt.Errorf("old_text is required for edit_file; use write_file to create or overwrite an artifact")
	}
	if err := rejectProtectedSourceArtifactWrite(args.Path, tctx); err != nil {
		return nil, err
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	data, err := tctx.GetFS().ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	content := string(data)
	if !strings.Contains(content, args.OldText) {
		return nil, fmt.Errorf("old_text not found in file")
	}

	var newContent string
	if args.ReplaceAll {
		newContent = strings.ReplaceAll(content, args.OldText, args.NewText)
	} else {
		newContent = strings.Replace(content, args.OldText, args.NewText, 1)
	}

	if err := tctx.GetFS().WriteFile(resolved, []byte(newContent), 0o644); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}

	proof := NewArtifactProof("workspace_file", args.Path, newContent, false).WithResolvedPath(resolved)
	return &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}, nil
}

// --- List Directory Tool ---

// ListDirectoryTool lists files and folders.
type ListDirectoryTool struct{}

func (t *ListDirectoryTool) Name() string { return "list_directory" }
func (t *ListDirectoryTool) Description() string {
	return "List files and folders in a workspace directory or in an absolute directory inside allowed_paths."
}
func (t *ListDirectoryTool) Risk() RiskLevel { return RiskCaution }
func (t *ListDirectoryTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed directory","default":"."}},"required":[]}`)
}
func (t *ListDirectoryTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	args.Path = "."
	if params != "" {
		_ = json.Unmarshal([]byte(params), &args)
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	entries, err := tctx.GetFS().ReadDir(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory: %w", err)
	}

	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() {
			b.WriteString(e.Name() + "/\n")
		} else {
			info, _ := e.Info()
			size := int64(0)
			if info != nil {
				size = info.Size()
			}
			fmt.Fprintf(&b, "%s (%d bytes)\n", e.Name(), size)
		}
	}
	proof := NewInspectionProof("directory_listing", t.Name(), args.Path, len(entries))
	return &Result{Output: b.String(), Metadata: proof.Metadata()}, nil
}

// --- Search Files Tool ---

// SearchFilesTool searches for text content across files.
type SearchFilesTool struct{}

func (t *SearchFilesTool) Name() string { return "search_files" }
func (t *SearchFilesTool) Description() string {
	return "Search for text content across workspace files or files under an absolute allowed directory, with line number reporting."
}
func (t *SearchFilesTool) Risk() RiskLevel { return RiskCaution }
func (t *SearchFilesTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Text to search for"},"path":{"type":"string","description":"Workspace-relative path or absolute allowed directory","default":"."},"limit":{"type":"integer","description":"Max results","default":20},"case_sensitive":{"type":"boolean","default":false}},"required":["query"]}`)
}
func (t *SearchFilesTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Query         string `json:"query"`
		Path          string `json:"path"`
		Limit         int    `json:"limit"`
		CaseSensitive bool   `json:"case_sensitive"`
	}
	args.Path = "."
	args.Limit = 20
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if args.Limit > 100 {
		args.Limit = 100
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	query := args.Query
	if !args.CaseSensitive {
		query = strings.ToLower(query)
	}

	var results []string
	count := 0
	maxWalk := 5000

	_ = tctx.GetFS().Walk(resolved, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || info.Size() > 1<<20 {
			return nil
		}
		maxWalk--
		if maxWalk <= 0 {
			return filepath.SkipAll
		}
		if count >= args.Limit {
			return filepath.SkipAll
		}

		// Skip binary files (simple heuristic).
		ext := strings.ToLower(filepath.Ext(path))
		binaryExts := map[string]bool{".exe": true, ".dll": true, ".so": true, ".bin": true, ".png": true, ".jpg": true, ".gif": true, ".pdf": true, ".zip": true, ".gz": true}
		if binaryExts[ext] {
			return nil
		}

		data, err := tctx.GetFS().ReadFile(path)
		if err != nil {
			return nil
		}

		content := string(data)
		searchContent := content
		if !args.CaseSensitive {
			searchContent = strings.ToLower(content)
		}

		lines := strings.Split(content, "\n")
		searchLines := strings.Split(searchContent, "\n")

		relPath, _ := filepath.Rel(tctx.Workspace, path)
		if relPath == "" {
			relPath = path
		}

		for i, line := range searchLines {
			if strings.Contains(line, query) {
				results = append(results, fmt.Sprintf("%s:%d: %s", relPath, i+1, strings.TrimSpace(lines[i])))
				count++
				if count >= args.Limit {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})

	if len(results) == 0 {
		proof := NewInspectionProof("content_search", t.Name(), args.Path, 0).WithQuery(args.Query)
		return &Result{Output: "no matches found", Metadata: proof.Metadata()}, nil
	}
	proof := NewInspectionProof("content_search", t.Name(), args.Path, len(results)).WithQuery(args.Query)
	return &Result{Output: strings.Join(results, "\n"), Metadata: proof.Metadata()}, nil
}

// --- Glob Files Tool ---

// GlobFilesTool finds files matching a pattern.
type GlobFilesTool struct{}

func (t *GlobFilesTool) Name() string { return "glob_files" }
func (t *GlobFilesTool) Description() string {
	return "Find files matching a wildcard pattern under the workspace or under an absolute path inside allowed_paths. Use actual filename extensions in patterns (for example `**/*.md`, `**/*.txt`, `**/*.go`)."
}
func (t *GlobFilesTool) Risk() RiskLevel { return RiskCaution }
func (t *GlobFilesTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Glob pattern using actual filename extensions (e.g., **/*.md or **/*.go)"},"path":{"type":"string","description":"Workspace-relative path or absolute allowed directory","default":"."},"limit":{"type":"integer","default":50}},"required":["pattern"]}`)
}
func (t *GlobFilesTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Limit   int    `json:"limit"`
	}
	args.Path = "."
	args.Limit = 50
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if args.Limit > 500 {
		args.Limit = 500
	}
	if args.Limit <= 0 {
		args.Limit = 50
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	matches, bounded, err := globFilesWithPattern(tctx.GetFS(), resolved, args.Pattern, args.Limit)
	if err != nil {
		return nil, fmt.Errorf("invalid glob pattern: %w", err)
	}

	totalMatches := len(matches)
	truncated := false
	if len(matches) > args.Limit {
		matches = matches[:args.Limit]
		truncated = true
	}

	// Convert to relative paths.
	var results []string
	for _, m := range matches {
		rel, _ := filepath.Rel(tctx.Workspace, m)
		if rel == "" {
			rel = m
		}
		results = append(results, rel)
	}

	if len(results) == 0 {
		proof := NewInspectionProof("file_glob", t.Name(), args.Path, 0).WithPattern(args.Pattern)
		if bounded {
			return &Result{Output: "matched at least 0 files before the recursive search limit was reached", Metadata: proof.Metadata()}, nil
		}
		return &Result{Output: "no files matched", Metadata: proof.Metadata()}, nil
	}
	proof := NewInspectionProof("file_glob", t.Name(), args.Path, totalMatches).WithPattern(args.Pattern)
	output := strings.Join(results, "\n")
	if bounded {
		output = fmt.Sprintf("matched at least %d files; showing first %d due to limit\n%s", totalMatches, len(results), output)
	} else if truncated {
		output = fmt.Sprintf("matched %d files; showing first %d due to limit\n%s", totalMatches, len(results), output)
	}
	return &Result{Output: output, Metadata: proof.Metadata()}, nil
}

func globFilesWithPattern(fs FileSystem, root, pattern string, limit int) ([]string, bool, error) {
	return globFilesWithPatternBounded(fs, root, pattern, limit, maxRecursiveGlobVisitedEntries)
}

func globFilesWithPatternBounded(fs FileSystem, root, pattern string, limit, maxVisited int) ([]string, bool, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, false, fmt.Errorf("pattern is required")
	}
	if !strings.Contains(pattern, "**") {
		matches, err := fs.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, false, err
		}
		sort.Strings(matches)
		return matches, false, nil
	}

	root = filepath.Clean(root)
	var matches []string
	bounded := false
	visited := 0
	err := fs.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		visited++
		if maxVisited > 0 && visited > maxVisited {
			bounded = true
			return errGlobLimitReached
		}
		if info == nil || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		ok, err := recursiveGlobMatch(pattern, rel)
		if err != nil {
			return err
		}
		if ok {
			matches = append(matches, path)
			if limit > 0 && len(matches) >= limit {
				bounded = true
				return errGlobLimitReached
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errGlobLimitReached) {
		return nil, false, err
	}
	sort.Strings(matches)
	return matches, bounded, nil
}

func recursiveGlobMatch(pattern, relPath string) (bool, error) {
	patternParts := cleanGlobSegments(pattern)
	pathParts := cleanGlobSegments(relPath)
	return matchGlobSegments(patternParts, pathParts)
}

func cleanGlobSegments(value string) []string {
	value = filepath.ToSlash(filepath.Clean(strings.TrimSpace(value)))
	value = strings.TrimPrefix(value, "./")
	value = strings.Trim(value, "/")
	if value == "" || value == "." {
		return nil
	}
	return strings.Split(value, "/")
}

func matchGlobSegments(patternParts, pathParts []string) (bool, error) {
	if len(patternParts) == 0 {
		return len(pathParts) == 0, nil
	}
	if patternParts[0] == "**" {
		if len(patternParts) == 1 {
			return true, nil
		}
		for i := 0; i <= len(pathParts); i++ {
			ok, err := matchGlobSegments(patternParts[1:], pathParts[i:])
			if err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	}
	if len(pathParts) == 0 {
		return false, nil
	}
	ok, err := pathmatch.Match(patternParts[0], pathParts[0])
	if err != nil || !ok {
		return ok, err
	}
	return matchGlobSegments(patternParts[1:], pathParts[1:])
}

// --- Bash Tool ---

// BashTool executes shell commands.
type BashTool struct{}

func (t *BashTool) Name() string { return "bash" }
func (t *BashTool) Description() string {
	return "Execute a shell command in the workspace. Use with caution."
}
func (t *BashTool) Risk() RiskLevel { return RiskDangerous }
func (t *BashTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"Shell command to execute"},"cwd":{"type":"string","default":"."},"timeout_seconds":{"type":"integer","default":20,"minimum":1,"maximum":120}},"required":["command"]}`)
}
func (t *BashTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Command        string `json:"command"`
		Cwd            string `json:"cwd"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	args.Cwd = "."
	args.TimeoutSeconds = 20
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if args.TimeoutSeconds < 1 {
		args.TimeoutSeconds = 1
	}
	if args.TimeoutSeconds > 120 {
		args.TimeoutSeconds = 120
	}

	resolved, err := resolvePath(tctx.Workspace, args.Cwd, tctx.AllowedPaths)
	if err != nil {
		return nil, err
	}

	timeout := time.Duration(args.TimeoutSeconds) * time.Second
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shellName, shellArgs := shellCommand(args.Command)
	stdout, stderr, err := tctx.GetRunner().Run(execCtx, shellName, shellArgs, resolved, nil)
	combined := string(stdout) + string(stderr)
	if err != nil {
		return &Result{Output: fmt.Sprintf("error: %v\n%s", err, combined)}, nil
	}

	return &Result{Output: combined}, nil
}

// --- Runtime Context Tool ---

// RuntimeContextTool reports agent runtime information.
type RuntimeContextTool struct{}

func (t *RuntimeContextTool) Name() string { return "get_runtime_context" }
func (t *RuntimeContextTool) Description() string {
	return "Report runtime context and effective sandbox constraints (workspace root, absolute-path allowlist, protected read-only inputs)."
}
func (t *RuntimeContextTool) Risk() RiskLevel { return RiskSafe }
func (t *RuntimeContextTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *RuntimeContextTool) Execute(_ context.Context, _ string, tctx *Context) (*Result, error) {
	relativeRule := "relative paths resolve inside the workspace root"
	if strings.TrimSpace(tctx.PathAnchor) != "" {
		relativeRule = "relative read/list/search/glob paths resolve inside the active inspection root"
	}
	absoluteRule := "absolute paths must fall under an allowed path; allowed paths are roots, so child files and subdirectories inherit access unless a narrower policy denies them"
	protected := "none"
	if len(tctx.ProtectedReadOnlyPaths) > 0 {
		protected = strings.Join(tctx.ProtectedReadOnlyPaths, ", ")
	}
	info := fmt.Sprintf(`Agent: %s
Session: %s
Workspace: %s
Active Inspection Root: %s
Channel: %s
Allowed Paths: %s
Effective Path Policy: %s; %s
Protected Read-Only Inputs: %s`,
		tctx.AgentID,
		tctx.SessionID,
		tctx.Workspace,
		emptyAsNone(tctx.PathAnchor),
		tctx.Channel,
		strings.Join(tctx.AllowedPaths, ", "),
		relativeRule,
		absoluteRule,
		protected,
	)
	return &Result{Output: info}, nil
}

func emptyAsNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

// --- Helpers ---

// resolvePath safely resolves a path within the workspace.
func resolvePath(workspace, path string, allowedPaths []string) (string, error) {
	return ResolvePath(path, workspace, &ToolSandboxSnapshot{AllowedPaths: allowedPaths})
}
