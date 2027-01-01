package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/pathargs"
)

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
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Workspace-relative path or absolute allowed path"},"offset":{"type":"integer","description":"Optional 1-based start line for paginated reads"},"limit":{"type":"integer","description":"Optional max lines to return when paginating"}},"required":["path"]}`)
}
func (t *ReadFileTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}

	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}

	data, err := readToolFile(tctx, resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if hints := suggestClosestSiblingFiles(resolved, 5); len(hints) > 0 {
				return nil, fmt.Errorf("%w (closest matches in %s: %s)", err, filepath.Base(filepath.Dir(resolved)), strings.Join(hints, ", "))
			}
		}
		return nil, err
	}

	// Refuse a binary file rather than returning its bytes under a success status. A caller that
	// believes it has the contents has no reason to try another approach, so the silent version of
	// this cost an agent ten tool calls and three host package installs when handed a PDF (KOP-152 (#389)).
	if description, remedy, isBinary := DescribeBinaryContent(data); isBinary {
		return nil, fmt.Errorf("%s is %s, not readable text: %s", args.Path, description, remedy)
	}

	fullText := string(data)
	out := paginateReadFileOutput(fullText, args.Offset, args.Limit, effectiveReadFileMaxBytes(tctx.ReadFileMaxBytes))
	proof := NewArtifactReadProof("workspace_file", args.Path, fullText)
	return &Result{Output: out, Metadata: proof.Metadata()}, nil
}

func sameResolvedPath(a, b string) bool {
	ca := strings.TrimSpace(a)
	cb := strings.TrimSpace(b)
	if ca == "" || cb == "" {
		return false
	}
	ca = canonicalSandboxPath(filepath.Clean(ca))
	cb = canonicalSandboxPath(filepath.Clean(cb))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func rejectProtectedSourceArtifactWrite(rawPath, resolved string, tctx *Context, resolveFn func(string) (string, error)) error {
	if tctx == nil || len(tctx.ProtectedReadOnlyPaths) == 0 {
		return nil
	}
	matches := func(candidate string) bool {
		if resolveFn != nil && resolved != "" {
			if candResolved, err := resolveFn(candidate); err == nil && sameResolvedPath(resolved, candResolved) {
				return true
			}
		}
		return sameResolvedPath(rawPath, candidate)
	}
	for _, protected := range tctx.ProtectedReadOnlyPaths {
		if matches(protected) {
			return fmt.Errorf("refusing to overwrite prompt-declared source artifact %q; use a read tool instead", rawPath)
		}
	}
	return nil
}

func attachTurnBackupMetadata(res *Result, backup TurnFileBackup) {
	if res == nil || backup.BackupPath == "" {
		return
	}
	meta := map[string]any{}
	if len(res.Metadata) > 0 {
		_ = json.Unmarshal(res.Metadata, &meta)
	}
	meta["backup_path"] = backup.BackupPath
	meta["reversible"] = true
	if raw, err := json.Marshal(meta); err == nil {
		res.Metadata = raw
	}
	res.Output += fmt.Sprintf(" (pre-edit backup: %s)", backup.BackupPath)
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
		Path     string
		Content  string `json:"content"`
		Text     string `json:"text"`
		Markdown string `json:"markdown"`
		NewText  string `json:"new_text"`
		Append   bool   `json:"append"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	// The destination alias list lives in pathargs so the policy rule that inspects this call
	// reads the SAME list. When they disagreed, edit_file with target_path=.env was written with
	// no inspection (KOP-203).
	args.Path = writeDestination(params)
	args.Content = firstNonEmpty(args.Content, args.Text, args.Markdown, args.NewText)
	if strings.TrimSpace(args.Path) == "" {
		return nil, fmt.Errorf("path is required")
	}
	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}
	if err := rejectProtectedSourceArtifactWrite(args.Path, resolved, tctx, tctx.ResolveReadPath); err != nil {
		return nil, err
	}

	backup, err := tctx.FileBackups.SnapshotBeforeWrite(tctx.GetFS(), resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to back up existing file before write: %w", err)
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
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("failed to close file: %w", err)
	}
	_ = tctx.FileBackups.RecordAfterWrite(tctx.GetFS(), resolved)

	proof := NewArtifactProof("workspace_file", args.Path, args.Content, args.Append).WithResolvedPath(resolved)
	res := &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}
	attachTurnBackupMetadata(res, backup)
	return res, nil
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
	resolveObsidianNote := func(raw string) (string, error) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return "", fmt.Errorf("path is required")
		}
		if filepath.IsAbs(p) {
			if filepath.Ext(p) == "" {
				p += ".md"
			}
			return resolvePath(vaultRoot, p, tctx.AllowedPaths)
		}
		p = strings.TrimPrefix(p, "/")
		if filepath.Ext(p) == "" {
			p += ".md"
		}
		return resolvePath(vaultRoot, filepath.Join(vaultRoot, p), tctx.AllowedPaths)
	}
	resolved, err := resolveObsidianNote(relPath)
	if err != nil {
		return nil, err
	}
	if err := rejectProtectedSourceArtifactWrite(relPath, resolved, tctx, resolveObsidianNote); err != nil {
		return nil, err
	}

	if int64(len(args.Content)) > core.MaxObsidianNoteBytes {
		return nil, fmt.Errorf("note exceeds maximum size of %d bytes", core.MaxObsidianNoteBytes)
	}

	backup, err := tctx.FileBackups.SnapshotBeforeWrite(tctx.GetFS(), resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to back up existing note before write: %w", err)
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
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("failed to close note: %w", err)
	}
	_ = tctx.FileBackups.RecordAfterWrite(tctx.GetFS(), resolved)

	proof := NewArtifactProof("obsidian_note", relPath, args.Content, args.Append).WithResolvedPath(resolved)
	res := &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}
	attachTurnBackupMetadata(res, backup)
	return res, nil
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
		Path       string
		OldText    string `json:"old_text"`
		NewText    string `json:"new_text"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	args.Path = writeDestination(params)
	if strings.TrimSpace(args.Path) == "" {
		return nil, fmt.Errorf("path is required")
	}
	if args.OldText == "" {
		return nil, fmt.Errorf("old_text is required for edit_file; use write_file to create or overwrite an artifact")
	}
	resolved, err := tctx.ResolveReadPath(args.Path)
	if err != nil {
		return nil, err
	}
	if err := rejectProtectedSourceArtifactWrite(args.Path, resolved, tctx, tctx.ResolveReadPath); err != nil {
		return nil, err
	}

	data, err := readToolFile(tctx, resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if hints := suggestClosestSiblingFiles(resolved, 5); len(hints) > 0 {
				return nil, fmt.Errorf("%w (closest matches in %s: %s)", err, filepath.Base(filepath.Dir(resolved)), strings.Join(hints, ", "))
			}
		}
		return nil, err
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

	backup, err := tctx.FileBackups.SnapshotBeforeWrite(tctx.GetFS(), resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to back up existing file before edit: %w", err)
	}

	if err := tctx.GetFS().WriteFile(resolved, []byte(newContent), 0o644); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}
	_ = tctx.FileBackups.RecordAfterWrite(tctx.GetFS(), resolved)

	proof := NewArtifactProof("workspace_file", args.Path, newContent, false).WithResolvedPath(resolved)
	res := &Result{
		Output:   proof.Output(),
		Metadata: proof.Metadata(),
	}
	attachTurnBackupMetadata(res, backup)
	return res, nil
}

// FileWriteSink is a tool that writes the file WriteDestination names. The declaration is
// structural: policy asks the registered tool whether it is a sink, never the tool's name.
// path_protection and config_protection read it (KOP-203).
type FileWriteSink interface {
	Tool
	// WriteDestination returns the file this call writes, or "" when the arguments name none.
	// It must be the same resolution Execute uses, so policy inspects the file that is written.
	WriteDestination(params string) string
}

// FileWriteSinkFor returns the registered tool as a FileWriteSink, or nil when reg is nil, the
// tool is not registered, or the tool does not declare itself a sink.
func FileWriteSinkFor(reg *Registry, name string) FileWriteSink {
	if reg == nil {
		return nil
	}
	sink, _ := reg.Get(name).(FileWriteSink)
	return sink
}

// WriteDestination implements FileWriteSink.
func (t *WriteFileTool) WriteDestination(params string) string { return writeDestination(params) }

// WriteDestination implements FileWriteSink.
func (t *EditFileTool) WriteDestination(params string) string { return writeDestination(params) }

// writeDestination resolves the file a write_file or edit_file call acts on. It is the ONLY place
// a builtin tool decides which argument holds its destination. Execute and the policy rules call
// it, so the file policy inspects is the file the tool writes.
func writeDestination(params string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(params), &fields); err != nil {
		return ""
	}
	return pathargs.FirstValue(fields, pathargs.FileAliases)
}

// readToolFile reads a file for a tool, refusing one over MaxFileBytes before its bytes are
// loaded. Checking the size after ReadFile, as read_file did, still loads a multi-gigabyte file
// into daemon memory first, and edit_file had no size check at all.
func readToolFile(tctx *Context, resolved string) ([]byte, error) {
	if info, err := tctx.GetFS().Stat(resolved); err == nil && info != nil && info.Size() > MaxFileBytes {
		return nil, fmt.Errorf("file exceeds 1MB limit (%d bytes)", info.Size())
	}
	data, err := tctx.GetFS().ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("failed to read file: %w", err)
	}
	if len(data) > MaxFileBytes { // the file grew between Stat and ReadFile
		return nil, fmt.Errorf("file exceeds 1MB limit (%d bytes)", len(data))
	}
	return data, nil
}
