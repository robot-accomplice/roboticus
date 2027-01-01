package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"roboticus/internal/llm"
)

// toolCallProgressStatus selects the live progress status line for a tool-call step.
// For models declared with silent_tool_calls = true (thinking models such as Gemma 4 / Qwen3),
// any non-empty content emitted alongside tool_calls is reasoning-budget spillover rather than
// intentional user-facing narration, so always emit the deterministic tool label instead.
func toolCallProgressStatus(model, route, narration string, calls []llm.ToolCall) string {
	if llm.ModelHasSilentToolCalls(model) || llm.ModelHasSilentToolCalls(route) {
		return formatToolCallProgressStatus(calls)
	}
	return strings.TrimSpace(narration)
}

// formatToolCallProgressStatus builds a concise, plain-language active-step line
// for models whose declarative model_capabilities.toml profile sets
// silent_tool_calls = true (emitting empty content alongside tool_calls) (#447).
func formatToolCallProgressStatus(calls []llm.ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	tc := calls[0]
	name := strings.ToLower(strings.TrimSpace(tc.Function.Name))
	if name == "" {
		return ""
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)

	shortPath := func(key string) string {
		raw, _ := args[key].(string)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		base := filepath.Base(filepath.Clean(raw))
		if base == "." || base == "/" || base == "" {
			return ""
		}
		return base
	}

	switch name {
	case "read_file":
		if f := shortPath("path"); f != "" {
			return "Reading " + f + "…"
		}
		return "Reading file…"
	case "list_directory":
		if d := shortPath("path"); d != "" {
			return "Inspecting " + d + "…"
		}
		return "Inspecting directory…"
	case "glob_files", "search_files":
		return "Searching files…"
	case "recall_memory":
		return "Checking memory…"
	case "web_search", "http_fetch", "browser_navigate", "browser_read_page":
		return "Checking web sources…"
	case "request_tools":
		return "Loading tools…"
	case "write_file", "edit_file":
		if f := shortPath("path"); f != "" {
			return "Updating " + f + "…"
		}
		return "Updating file…"
	default:
		label := strings.ReplaceAll(strings.ReplaceAll(name, "_", " "), "-", " ")
		return "Running " + label + "…"
	}
}
