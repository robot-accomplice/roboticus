package hostresources

import (
	"encoding/json"
	"strings"
)

// Snapshot captures machine-state evidence that makes a benchmark row or RCA
// artifact interpretable. A missing snapshot is a measurement defect; a partial
// snapshot is still useful if it records its own collection errors.
type Snapshot struct {
	CollectedAt          string   `json:"collected_at"`
	CPUPercent           float64  `json:"cpu_percent,omitempty"`
	Load1                float64  `json:"load_1,omitempty"`
	Load5                float64  `json:"load_5,omitempty"`
	Load15               float64  `json:"load_15,omitempty"`
	MemoryTotalBytes     uint64   `json:"memory_total_bytes,omitempty"`
	MemoryAvailableBytes uint64   `json:"memory_available_bytes,omitempty"`
	MemoryUsedBytes      uint64   `json:"memory_used_bytes,omitempty"`
	MemoryUsedPercent    float64  `json:"memory_used_percent,omitempty"`
	SwapTotalBytes       uint64   `json:"swap_total_bytes,omitempty"`
	SwapUsedBytes        uint64   `json:"swap_used_bytes,omitempty"`
	SwapUsedPercent      float64  `json:"swap_used_percent,omitempty"`
	OllamaRSSBytes       uint64   `json:"ollama_rss_bytes,omitempty"`
	LocalModelRSSBytes   uint64   `json:"local_model_rss_bytes,omitempty"`
	KoposRSSBytes        uint64   `json:"kopos_rss_bytes,omitempty"`
	Errors               []string `json:"errors,omitempty"`
}

func (s Snapshot) Empty() bool {
	return s.CPUPercent == 0 &&
		s.Load1 == 0 &&
		s.Load5 == 0 &&
		s.Load15 == 0 &&
		s.MemoryTotalBytes == 0 &&
		s.MemoryAvailableBytes == 0 &&
		s.MemoryUsedBytes == 0 &&
		s.MemoryUsedPercent == 0 &&
		s.SwapTotalBytes == 0 &&
		s.SwapUsedBytes == 0 &&
		s.SwapUsedPercent == 0 &&
		s.OllamaRSSBytes == 0 &&
		s.LocalModelRSSBytes == 0 &&
		s.KoposRSSBytes == 0 &&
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
