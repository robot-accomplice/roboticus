package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
)

// The local-model advisor is the GROUNDED concierge surface: rather than letting a
// small local model guess at hardware or model names, these two tools give it real,
// pinned facts (detected RAM/CPU + the curated catalog with which entries fit) and a
// safe, validated way to apply a choice. recommend_local_model is read-only; the
// running model uses it to advise. set_local_model writes the config through the
// canonical core.SetLocalChatHostModel path (validated + audited), and only ever to
// a catalog entry — never an arbitrary repo the model invented.

const gib = 1 << 30

// RecommendLocalModelTool reports detected hardware and the catalog of local chat
// models with which ones fit, plus the deterministic recommendation. Read-only.
type RecommendLocalModelTool struct{}

func NewRecommendLocalModelTool() *RecommendLocalModelTool { return &RecommendLocalModelTool{} }

func (t *RecommendLocalModelTool) Name() string { return "recommend_local_model" }
func (t *RecommendLocalModelTool) Description() string {
	return "Recommend a local chat model suited to THIS machine's hardware. Detects system RAM and " +
		"CPU and returns the curated catalog (model id, label, size, RAM needed, and whether it fits) " +
		"plus the deterministic best fit. Use this to ground any advice about which local model to run " +
		"before suggesting one; do not guess model names or sizes. Apply a choice with set_local_model."
}
func (t *RecommendLocalModelTool) Risk() RiskLevel { return RiskCaution }
func (t *RecommendLocalModelTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

type catalogEntryView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	SizeGB   string `json:"size_gb"`
	MinRAMGB string `json:"min_ram_gb"`
	Fits     bool   `json:"fits_this_machine"`
}

func (t *RecommendLocalModelTool) Execute(ctx context.Context, _ string, _ *Context) (*Result, error) {
	snap := hostsampler.Sample(ctx)
	ramBytes := snap.MemoryTotalBytes

	entries := make([]catalogEntryView, 0)
	for _, m := range llm.ChatCatalog() {
		entries = append(entries, catalogEntryView{
			ID:       m.ID,
			Label:    m.Label,
			SizeGB:   fmt.Sprintf("%.1f", float64(m.GGUF.Size)/gib),
			MinRAMGB: fmt.Sprintf("%.0f", float64(m.MinRAMBytes)/gib),
			Fits:     m.FitsRAM(ramBytes),
		})
	}

	out := struct {
		DetectedRAMGB    string             `json:"detected_ram_gb"`
		DetectedCPUCount int                `json:"detected_cpu_count"`
		RAMDetected      bool               `json:"ram_detected"`
		RecommendedID    string             `json:"recommended_id"`
		CurrentModelID   string             `json:"current_model_id,omitempty"`
		Catalog          []catalogEntryView `json:"catalog"`
		ApplyWith        string             `json:"apply_with"`
		ActivationNote   string             `json:"activation_note"`
	}{
		DetectedRAMGB:    fmt.Sprintf("%.1f", float64(ramBytes)/gib),
		DetectedCPUCount: runtime.NumCPU(),
		RAMDetected:      ramBytes > 0,
		RecommendedID:    llm.SelectChatModel(ramBytes).ID,
		CurrentModelID:   currentLocalChatModelID(),
		Catalog:          entries,
		ApplyWith:        "set_local_model",
		ActivationNote:   "A change takes effect after roboticus restarts; the model downloads and is SHA-verified on first start.",
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal recommendation: %w", err)
	}
	return &Result{Output: string(data), Source: "builtin"}, nil
}

// currentLocalChatModelID reports the catalog id of the currently-configured local
// chat model, or "" if the host is disabled or pinned to a non-catalog model. Best
// effort: a config read failure is reported as no current model, not an error.
func currentLocalChatModelID() string {
	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		return ""
	}
	spec, enabled := llm.EffectiveChatHost(&cfg)
	if !enabled {
		return ""
	}
	for _, m := range llm.ChatCatalog() {
		if m.GGUF.SHA256 == spec.SHA256 {
			return m.ID
		}
	}
	return ""
}

// SetLocalModelTool switches the bundled local chat host to a catalog model and
// enables it. It writes through the canonical, validated core.SetLocalChatHostModel
// path and is constrained to catalog ids, so the model cannot pin an arbitrary or
// unverified download.
type SetLocalModelTool struct {
	store *db.Store
}

func NewSetLocalModelTool(store *db.Store) *SetLocalModelTool {
	return &SetLocalModelTool{store: store}
}

func (t *SetLocalModelTool) Name() string { return "set_local_model" }
func (t *SetLocalModelTool) Description() string {
	return "Switch the bundled local chat model to a catalog entry and enable it, ONLY when the user " +
		"asks to set, switch, or install a specific local model. Pass the catalog id from " +
		"recommend_local_model (e.g. \"qwen2.5-7b\"). The change is written to config and takes effect " +
		"after roboticus restarts; the model downloads and is SHA-verified on first start. Do not call " +
		"this on your own initiative or with an id that is not in the catalog."
}
func (t *SetLocalModelTool) Risk() RiskLevel { return RiskDangerous }
func (t *SetLocalModelTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"id": {
				"type": "string",
				"description": "Catalog model id to switch to (from recommend_local_model), e.g. \"qwen2.5-7b\"."
			}
		},
		"required": ["id"]
	}`)
}

func (t *SetLocalModelTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return nil, fmt.Errorf("database store not available")
	}
	args := struct {
		ID string `json:"id"`
	}{}
	if params != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid parameters: %w", err)
		}
	}
	id := strings.TrimSpace(args.ID)
	model, ok := llm.ChatModelByID(id)
	if !ok {
		return nil, fmt.Errorf("unknown local model id %q; call recommend_local_model for valid ids (%s)", id, knownChatModelIDs())
	}

	path, err := core.SetLocalChatHostModel(ctx, t.store, core.GGUFSpecConfig{
		Repo:     model.GGUF.Repo,
		Revision: model.GGUF.Revision,
		File:     model.GGUF.File,
		SHA256:   model.GGUF.SHA256,
		Size:     model.GGUF.Size,
	}, llm.SidecarChatProviderName)
	if err != nil {
		return nil, fmt.Errorf("set local chat model: %w", err)
	}

	out := struct {
		Status         string `json:"status"`
		Model          string `json:"model"`
		ConfigPath     string `json:"config_path"`
		ActivationNote string `json:"activation_note"`
	}{
		Status:         "configured",
		Model:          model.Label,
		ConfigPath:     path,
		ActivationNote: "Restart roboticus to activate; the model downloads and is SHA-verified on first start.",
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal result: %w", err)
	}
	return &Result{Output: string(data), Source: "builtin"}, nil
}

func knownChatModelIDs() string {
	ids := make([]string, 0)
	for _, m := range llm.ChatCatalog() {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, ", ")
}
