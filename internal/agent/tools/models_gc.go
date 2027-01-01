package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// GCModelsTool lets the agent list or reclaim orphaned GGUF model weights in
// the instance embedder directory, matching `roboticus models gc` (KOP-73).
// Calls the same shared llm.OrphanedGGUFs function the CLI uses so active
// embedder and local chat host weights are never touched.
//
// Defaults to dry-run (apply=false); deleting weights requires apply=true and
// operator approval (RiskDangerous).
type GCModelsTool struct {
	fallbackCfg *core.Config
	cfgHolder   *core.ConfigHolder
}

// NewGCModelsTool creates an approval-gated model weight GC tool.
func NewGCModelsTool(fallback *core.Config, holder *core.ConfigHolder) *GCModelsTool {
	return &GCModelsTool{fallbackCfg: fallback, cfgHolder: holder}
}

// SetConfigHolder attaches the live atomic ConfigHolder after boot wiring.
func (t *GCModelsTool) SetConfigHolder(h *core.ConfigHolder) { t.cfgHolder = h }

func (t *GCModelsTool) Name() string { return "gc_models" }

func (t *GCModelsTool) Risk() RiskLevel { return RiskDangerous }

func (t *GCModelsTool) Description() string {
	return "List, or with apply=true delete, orphaned GGUF model weights in the instance embedder directory that are not in active use. Matches `roboticus models gc`. Defaults to a dry run (apply=false); active embedder and chat host weights are never touched."
}

func (t *GCModelsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"apply": {
				"type": "boolean",
				"description": "When true, delete orphaned GGUF files. Defaults to false (dry run).",
				"default": false
			}
		}
	}`)
}

func (t *GCModelsTool) currentConfig() *core.Config {
	if t.cfgHolder != nil {
		if cur := t.cfgHolder.Current(); cur != nil {
			return cur
		}
	}
	return t.fallbackCfg
}

func (t *GCModelsTool) Execute(_ context.Context, params string, _ *Context) (*Result, error) {
	cfg := t.currentConfig()
	if cfg == nil {
		return nil, fmt.Errorf("configuration is unavailable")
	}

	var args struct {
		Apply bool `json:"apply"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid gc_models arguments: %w", err)
		}
	}

	if llm.GGUFCacheReadOnly(cfg) {
		return &Result{
			Output: "Model cache is read-only (shared GGUF cache); nothing to reclaim.",
			Source: "builtin",
		}, nil
	}

	orphans, err := llm.OrphanedGGUFs(cfg)
	if err != nil {
		return nil, fmt.Errorf("scan orphaned model weights: %w", err)
	}
	if len(orphans) == 0 {
		return &Result{
			Output: "No orphaned model weights; nothing to reclaim.",
			Source: "builtin",
		}, nil
	}

	var b strings.Builder
	var totalBytes int64
	for _, o := range orphans {
		fmt.Fprintf(&b, "- %s (%s)\n", o.Name, formatByteSize(o.SizeBytes))
		totalBytes += o.SizeBytes
	}

	if !args.Apply {
		fmt.Fprintf(&b, "\nDry run: %d orphaned weight(s), %s reclaimable. Re-run with apply=true to delete.",
			len(orphans), formatByteSize(totalBytes))
		return &Result{Output: b.String(), Source: "builtin"}, nil
	}

	var reclaimedBytes int64
	removed := 0
	var failed []string
	for _, o := range orphans {
		if err := os.Remove(o.Path); err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", o.Name, err))
			continue
		}
		reclaimedBytes += o.SizeBytes
		removed++
	}
	fmt.Fprintf(&b, "\nReclaimed %s from %d weight file(s).", formatByteSize(reclaimedBytes), removed)
	if len(failed) > 0 {
		fmt.Fprintf(&b, " Failed to remove (%d): %s.", len(failed), strings.Join(failed, "; "))
	}
	return &Result{Output: b.String(), Source: "builtin"}, nil
}

func formatByteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
