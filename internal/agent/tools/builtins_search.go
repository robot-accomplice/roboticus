// Code organization: part of package tools, split from builtins.go (~500-line cap).

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/security"
)

// --- List Directory Tool ---

// ListDirectoryTool lists files and folders.
type ListDirectoryTool struct{}

func (t *ListDirectoryTool) Name() string { return "list_directory" }
func (t *ListDirectoryTool) Description() string {
	return "List files and folders (with byte sizes and UTC modification times) in a workspace directory or in an absolute directory inside allowed_paths."
}
func (t *ListDirectoryTool) Risk() RiskLevel { return RiskCaution }
func (t *ListDirectoryTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed directory","default":"."},"offset":{"type":"integer","description":"0-based entry offset for pagination","default":0},"limit":{"type":"integer","description":"Maximum entries to return (0 uses configured default)"}},"required":[]}`)
}
func (t *ListDirectoryTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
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

	total := len(entries)
	start := max(args.Offset, 0)
	if start > total {
		start = total
	}
	limit := args.Limit
	if limit <= 0 {
		limit = effectiveListDirectoryMaxEntries(tctx.ListDirectoryMaxEntries)
	}
	end := total
	if limit > 0 && start+limit < end {
		end = start + limit
	}

	var b strings.Builder
	for _, e := range entries[start:end] {
		if e.IsDir() {
			b.WriteString(e.Name() + "/\n")
		} else {
			info, _ := e.Info()
			if info != nil {
				fmt.Fprintf(&b, "%s (%d bytes, modified %s)\n", e.Name(), info.Size(), info.ModTime().UTC().Format(time.RFC3339))
			} else {
				fmt.Fprintf(&b, "%s (0 bytes)\n", e.Name())
			}
		}
	}
	if end < total {
		fmt.Fprintf(&b, "[showing %d-%d of %d entries; pass offset=%d, a subdirectory, or use glob_files to narrow results]\n", start+1, end, total, end)
	}
	proof := NewInspectionProof("directory_listing", t.Name(), args.Path, total)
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
		if terms := multiWordSearchTerms(query); len(terms) >= 2 {
			fallback := searchFilesMultiTerm(tctx, resolved, terms, args.CaseSensitive, args.Limit)
			if len(fallback) > 0 {
				header := fmt.Sprintf("no exact phrase matches for %q; showing %d multi-term fallback match(es):", args.Query, len(fallback))
				proof := NewInspectionProof("content_search", t.Name(), args.Path, len(fallback)).WithQuery(args.Query)
				return &Result{Output: header + "\n" + strings.Join(fallback, "\n"), Metadata: proof.Metadata()}, nil
			}
		}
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
	return "Find files whose path matches a wildcard pattern under the workspace or under an absolute path inside allowed_paths. Match by the real extension (`**/*.md` for markdown, `**/*.go`) or by part of the name (`**/*roadmap*` finds every file whose name contains \"roadmap\")."
}
func (t *GlobFilesTool) Risk() RiskLevel { return RiskCaution }
func (t *GlobFilesTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Glob pattern: by the real extension (e.g., **/*.md for markdown) or by part of the name (e.g., **/*roadmap*)"},"path":{"type":"string","description":"Workspace-relative path or absolute allowed directory","default":"."},"limit":{"type":"integer","default":50}},"required":["pattern"]}`)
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
		return &Result{Output: globNoMatchSummary(tctx.GetFS(), resolved), Metadata: proof.Metadata()}, nil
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

// --- Bash Tool ---

// BashTool executes shell commands.
type BashTool struct{}

func (t *BashTool) Name() string { return "bash" }
func (t *BashTool) Description() string {
	return "Execute a shell command in the workspace. Use with caution. The command runs in a sandbox: " +
		"it can write only in the workspace, in $TMPDIR (a private temporary folder) and in configured " +
		"allowed paths. A write anywhere else, /tmp included, fails with \"Operation not permitted\"."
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
	// The unconfined path drops the filesystem rules only: its env is scrubbed too (KOP-313).
	env := security.ChildEnv(os.Environ(), tctx.BashEnvPassthrough)
	if !tctx.BashUnconfined {
		shellName, shellArgs, env, err = confineBash(tctx, shellName, shellArgs)
		if err != nil {
			if errors.Is(err, security.ErrConfinementUnsupported) {
				return nil, fmt.Errorf("bash cannot run on this host: %w", err)
			}
			return nil, fmt.Errorf("bash refused: the command could not be confined, so it was not run: %w", err)
		}
	}
	stdout, stderr, err := tctx.GetRunner().Run(execCtx, shellName, shellArgs, resolved, env)
	combined := string(stdout) + string(stderr)
	if err != nil {
		// Keep the output text as-is (it is honest) and correct the STATUS: a subprocess killed by
		// turn cancellation was persisted as success because Outcome was left unset (KOP-146 (#383)).
		return &Result{
			Output:  fmt.Sprintf("error: %v\n%s", err, combined),
			Outcome: OutcomeForExecError(ctx, execCtx, err),
		}, nil
	}

	note := "[note: shell command changes are not backed up and cannot be undone via /undo]"
	out := combined
	if strings.TrimSpace(out) == "" {
		out = note
	} else {
		out = strings.TrimRight(out, "\n") + "\n" + note
	}
	return &Result{
		Output:   out,
		Metadata: json.RawMessage(`{"reversible":false}`),
	}, nil
}

// --- Runtime Context Tool ---

// RuntimeContextTool reports agent runtime information.
type RuntimeContextTool struct{}

func (t *RuntimeContextTool) Name() string { return "get_runtime_context" }
func (t *RuntimeContextTool) Description() string {
	return "Report runtime context and effective constraints: workspace root, absolute-path allowlist, protected read-only inputs, and the browser actuation posture (whether clicks and typing actually execute). Consult it BEFORE planning a task that depends on acting on a page."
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
Protected Read-Only Inputs: %s
Browser Actuation: %s`,
		tctx.AgentID,
		tctx.SessionID,
		tctx.Workspace,
		emptyAsNone(tctx.PathAnchor),
		tctx.Channel,
		strings.Join(tctx.AllowedPaths, ", "),
		relativeRule,
		absoluteRule,
		protected,
		emptyAsNone(tctx.BrowserActuation),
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

const maxGlobNoMatchSummaryEntries = 10

func globNoMatchSummary(fs FileSystem, dir string) string {
	entries, err := fs.ReadDir(dir)
	if err != nil || len(entries) > maxGlobNoMatchSummaryEntries {
		return "no files matched"
	}
	if len(entries) == 0 {
		return "no files matched (directory is empty)"
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	if len(names) == 1 {
		return fmt.Sprintf("no files matched (directory contains 1 entry: %s)", names[0])
	}
	return fmt.Sprintf("no files matched (directory contains %d entries: %s)", len(names), strings.Join(names, ", "))
}
