package teaming

import "time"

// Capability constants for multi-instance A2A peer teaming.
const (
	CapStatus           = "status"
	CapDelegate         = "delegate"
	CapMemoryQuery      = "memory_query"
	CapMemoryShare      = "memory_share"
	CapArtifactTransfer = "artifact_transfer"
)

// AllCapabilities lists every teaming capability enabled by default when a peer's
// capabilities slice is omitted in config.
var AllCapabilities = []string{
	CapStatus,
	CapDelegate,
	CapMemoryQuery,
	CapMemoryShare,
	CapArtifactTransfer,
}

// HeaderPeerHandle identifies the calling Roboticus peer on A2A v1 requests.
const HeaderPeerHandle = "X-Roboticus-Peer"

// PeerStatus is returned by GET /api/a2a/v1/status.
type PeerStatus struct {
	PeerName          string   `json:"peer_name"`
	AgentName         string   `json:"agent_name"`
	Version           string   `json:"version"`
	PrimaryModel      string   `json:"primary_model,omitempty"`
	RunningTurns      int      `json:"running_turns"`
	CanServe          bool     `json:"can_serve"`
	Capabilities      []string `json:"capabilities"`
	AuthorityGranted  string   `json:"authority_granted"`
	MemoryAvailableGB float64  `json:"memory_available_gb,omitempty"`
	Load1             float64  `json:"load_1,omitempty"`
	CheckedAt         string   `json:"checked_at"`
}

// DelegateRequest is the payload for POST /api/a2a/v1/delegate.
type DelegateRequest struct {
	Prompt    string `json:"prompt"`
	SessionID string `json:"session_id,omitempty"`
	Context   string `json:"context,omitempty"`
}

// DelegateJob represents an asynchronous delegated turn on a peer instance.
type DelegateJob struct {
	JobID       string    `json:"job_id"`
	PeerHandle  string    `json:"peer_handle"`
	Status      string    `json:"status"` // queued, running, completed, failed
	SessionID   string    `json:"session_id,omitempty"`
	Output      string    `json:"output,omitempty"`
	Model       string    `json:"model,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	DurationMs  int64     `json:"duration_ms,omitempty"`
}

// MemoryQueryRequest is the payload for POST /api/a2a/v1/memory/query.
type MemoryQueryRequest struct {
	Query    string `json:"query"`
	Category string `json:"category,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// MemoryItem is a single semantic memory/knowledge entry returned by a peer.
type MemoryItem struct {
	ID         string  `json:"id"`
	Category   string  `json:"category"`
	Key        string  `json:"key"`
	Content    string  `json:"content"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source,omitempty"`
	UpdatedAt  string  `json:"updated_at,omitempty"`
}

// MemoryQueryResponse is returned by POST /api/a2a/v1/memory/query.
type MemoryQueryResponse struct {
	PeerName string       `json:"peer_name"`
	Items    []MemoryItem `json:"items"`
}

// MemoryShareRequest is the payload for POST /api/a2a/v1/memory/share.
type MemoryShareRequest struct {
	Category   string  `json:"category,omitempty"`
	Key        string  `json:"key"`
	Content    string  `json:"content"`
	Confidence float64 `json:"confidence,omitempty"`
}

// MemoryShareResponse is returned by POST /api/a2a/v1/memory/share.
type MemoryShareResponse struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Key      string `json:"key"`
	Source   string `json:"source"`
}

// ArtifactTransferRequest is the payload for POST /api/a2a/v1/artifacts.
type ArtifactTransferRequest struct {
	RelPath       string `json:"rel_path"`
	ContentBase64 string `json:"content_base64"`
	SHA256        string `json:"sha256,omitempty"`
	Note          string `json:"note,omitempty"`
}

// ArtifactTransferResponse is returned by POST /api/a2a/v1/artifacts.
type ArtifactTransferResponse struct {
	SavedPath string `json:"saved_path"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
}
