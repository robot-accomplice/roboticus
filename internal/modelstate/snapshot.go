// Package modelstate defines the pure, serializable Snapshot value type that
// captures model/provider execution preconditions. It intentionally carries no
// live-probing logic (and therefore no net/http dependency) so persistence-layer
// packages can serialize and deserialize snapshots cheaply; live runtime-state
// probing lives in the sibling package internal/modelsampler.
package modelstate

import (
	"encoding/json"
	"strings"
)

// Snapshot captures model/provider execution preconditions that make a
// benchmark result interpretable. Host-resource state tells us whether the
// machine was underwater; model state tells us whether the specific model was
// actually installed, loaded, and reachable.
type Snapshot struct {
	CollectedAt        string `json:"collected_at"`
	Model              string `json:"model,omitempty"`
	Provider           string `json:"provider,omitempty"`
	IsLocal            bool   `json:"is_local,omitempty"`
	ProviderConfigured bool   `json:"provider_configured,omitempty"`
	ProviderReachable  bool   `json:"provider_reachable,omitempty"`
	ModelAvailable     bool   `json:"model_available,omitempty"`
	ModelLoaded        bool   `json:"model_loaded,omitempty"`
	// ServedModel is the file a local llama-server/MLX server reported it had loaded (basename of
	// its /v1/models id). It is the ground truth for which model answered a row, since the label
	// in Model is only what was asked for.
	ServedModel        string   `json:"served_model,omitempty"`
	StateClass         string   `json:"state_class,omitempty"`
	ProviderHTTPStatus int      `json:"provider_http_status,omitempty"`
	OllamaSizeBytes    uint64   `json:"ollama_size_bytes,omitempty"`
	OllamaVRAMBytes    uint64   `json:"ollama_vram_bytes,omitempty"`
	Errors             []string `json:"errors,omitempty"`
}

func (s Snapshot) Empty() bool {
	return s.Model == "" &&
		s.Provider == "" &&
		!s.IsLocal &&
		!s.ProviderConfigured &&
		!s.ProviderReachable &&
		!s.ModelAvailable &&
		!s.ModelLoaded &&
		s.ServedModel == "" &&
		s.StateClass == "" &&
		s.ProviderHTTPStatus == 0 &&
		s.OllamaSizeBytes == 0 &&
		s.OllamaVRAMBytes == 0 &&
		len(s.Errors) == 0
}

func Marshal(snapshot *Snapshot) string {
	if snapshot == nil {
		return ""
	}
	buf, err := json.Marshal(snapshot)
	if err != nil {
		return ""
	}
	return string(buf)
}

func FromJSON(raw string) *Snapshot {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return nil
	}
	return &snapshot
}

func MarshalList(snapshots []Snapshot) string {
	if len(snapshots) == 0 {
		return ""
	}
	buf, err := json.Marshal(snapshots)
	if err != nil {
		return ""
	}
	return string(buf)
}

func ListFromJSON(raw string) []Snapshot {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var snapshots []Snapshot
	if err := json.Unmarshal([]byte(raw), &snapshots); err != nil {
		return nil
	}
	return snapshots
}
