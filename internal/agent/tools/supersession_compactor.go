// Code organization: declared supersession-compaction contracts for built-in tools (KOP-178).
package tools

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	// supersededReadPageNote replaces the body of an older browser_read_page result.
	supersededReadPageNote = "[superseded: a newer browser_read_page replaced this page. Its element refs were invalidated and can no longer be actuated, and its text is no longer current. Read the page again if you need its content.]"
	// supersededMarkerPrefix identifies a result already replaced by a supersession breadcrumb.
	supersededMarkerPrefix = "[superseded:"
)

// --- browser_read_page (global supersession: one browser, one live page) ---

func (t *BrowserReadPageTool) SupersessionKey(_ string) (string, bool) {
	return "*", true
}

func (t *BrowserReadPageTool) CompactSuperseded(content string, metadata json.RawMessage, keepText bool) (string, bool) {
	payload := content
	if len(metadata) > 0 && json.Valid(metadata) {
		payload = string(metadata)
	}
	return stripReadPageElements(payload, keepText)
}

func stripReadPageElements(content string, keepText bool) (string, bool) {
	var env struct {
		Result struct {
			Value struct {
				URL      string            `json:"url"`
				Title    string            `json:"title"`
				Text     string            `json:"text"`
				Elements []json.RawMessage `json:"elements"`
				More     int               `json:"more,omitempty"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(content), &env); err != nil {
		return "", false
	}
	v := env.Result.Value
	if len(v.Elements) == 0 && (keepText || v.Text == "") {
		return "", false
	}

	value := map[string]any{
		"url":              v.URL,
		"title":            v.Title,
		"elements_omitted": len(v.Elements),
		"note":             supersededReadPageNote,
	}
	if keepText && v.Text != "" {
		value["text"] = v.Text
	}
	shrunk := map[string]any{"result": map[string]any{"value": value}}
	b, err := json.Marshal(shrunk)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// --- browser_read_text (global supersession: one browser, one live page) ---

func (t *BrowserReadTextTool) SupersessionKey(_ string) (string, bool) {
	return "*", true
}

func (t *BrowserReadTextTool) CompactSuperseded(content string, _ json.RawMessage, keepText bool) (string, bool) {
	if keepText || isAlreadySuperseded(content) {
		return "", false
	}
	return "[superseded: a newer browser_read_text replaced this page text. Call browser_read_text again if you need the current page content.]", true
}

// --- list_directory (path-scoped supersession) ---

func (t *ListDirectoryTool) SupersessionKey(argsJSON string) (string, bool) {
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil && strings.TrimSpace(argsJSON) != "" {
		return "", false
	}
	return normalizeSupersessionPath(args.Path, "."), true
}

func (t *ListDirectoryTool) CompactSuperseded(content string, _ json.RawMessage, keepText bool) (string, bool) {
	if keepText || isAlreadySuperseded(content) {
		return "", false
	}
	return "[superseded: a newer list_directory replaced this listing for the same path. Call list_directory again if you need the current entries.]", true
}

// --- glob_files (path + pattern scoped supersession) ---

func (t *GlobFilesTool) SupersessionKey(argsJSON string) (string, bool) {
	var args struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", false
	}
	pattern := strings.TrimSpace(args.Pattern)
	if pattern == "" {
		return "", false
	}
	return normalizeSupersessionPath(args.Path, ".") + "\x00" + pattern, true
}

func (t *GlobFilesTool) CompactSuperseded(content string, _ json.RawMessage, keepText bool) (string, bool) {
	if keepText || isAlreadySuperseded(content) {
		return "", false
	}
	return "[superseded: a newer glob_files replaced this match list for the same path and pattern. Call glob_files again if you need the current matches.]", true
}

// --- read_file (path-scoped supersession for full-file reads only) ---

func (t *ReadFileTool) SupersessionKey(argsJSON string) (string, bool) {
	var args struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", false
	}
	// Partial slice reads (offset/limit) inspect different line ranges and must not supersede each other.
	if args.Offset > 0 || args.Limit > 0 {
		return "", false
	}
	p := strings.TrimSpace(args.Path)
	if p == "" {
		return "", false
	}
	return normalizeSupersessionPath(p, ""), true
}

func (t *ReadFileTool) CompactSuperseded(content string, _ json.RawMessage, keepText bool) (string, bool) {
	if keepText || isAlreadySuperseded(content) {
		return "", false
	}
	return fmt.Sprintf("[superseded: a newer read_file replaced this earlier full-file read (%d bytes omitted). Call read_file again if you need its content.]", len(content)), true
}

func normalizeSupersessionPath(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	return filepath.Clean(trimmed)
}

func isAlreadySuperseded(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), supersededMarkerPrefix)
}
