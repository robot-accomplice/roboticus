package listen

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// SpeakerVoiceprint stores one enrolled speaker's L2-normalized embedding vector
// and optional per-speaker authority override ("external", "peer", or "operator").
type SpeakerVoiceprint struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Authority   string    `json:"authority,omitempty"`
	Embedding   []float32 `json:"embedding"`
	SampleCount int       `json:"sample_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SpeakerMatch describes the outcome of verifying one utterance against enrolled voiceprints.
type SpeakerMatch struct {
	Authority  string  // resolved authority: "drop", "external", "peer", or "operator"
	Speaker    string  // matched speaker name (empty if unknown or verification disabled)
	Matched    bool    // true when similarity >= min_similarity
	Similarity float64 // highest cosine similarity observed
	Drop       bool    // true when unknown speaker should be ignored (unknown_authority == "drop")
}

// SpeakerEmbedder extracts a fixed-length speaker embedding vector from 16 kHz mono WAV audio.
type SpeakerEmbedder interface {
	Embed(ctx context.Context, wavBytes []byte) ([]float32, error)
}

// VoiceprintStore persists enrolled speaker voiceprints atomically in a JSON file.
type VoiceprintStore struct {
	path string
	mu   sync.RWMutex
	list []SpeakerVoiceprint
}

// NewVoiceprintStore opens or initializes a voiceprint store at path.
func NewVoiceprintStore(path string) (*VoiceprintStore, error) {
	s := &VoiceprintStore{path: path}
	if err := s.Load(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

// Load refreshes the in-memory voiceprints from disk.
func (s *VoiceprintStore) Load() error {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var loaded []SpeakerVoiceprint
	if err := json.Unmarshal(data, &loaded); err != nil {
		return fmt.Errorf("parse voiceprints: %w", err)
	}
	s.mu.Lock()
	s.list = loaded
	s.mu.Unlock()
	return nil
}

// List returns a snapshot of all enrolled voiceprints.
func (s *VoiceprintStore) List() []SpeakerVoiceprint {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make([]SpeakerVoiceprint, len(s.list))
	copy(out, s.list)
	s.mu.RUnlock()
	return out
}

// Upsert inserts or replaces a speaker voiceprint by case-insensitive Name and saves atomically.
func (s *VoiceprintStore) Upsert(vp SpeakerVoiceprint) error {
	if s == nil {
		return fmt.Errorf("voiceprint store is nil")
	}
	vp.Name = strings.TrimSpace(vp.Name)
	if vp.Name == "" {
		return fmt.Errorf("speaker name is required")
	}
	if len(vp.Embedding) == 0 {
		return fmt.Errorf("speaker embedding is empty")
	}
	vp.Embedding = l2Normalize(vp.Embedding)
	now := time.Now().UTC()
	if vp.CreatedAt.IsZero() {
		vp.CreatedAt = now
	}
	vp.UpdatedAt = now
	if vp.ID == "" {
		vp.ID = strings.ToLower(strings.ReplaceAll(vp.Name, " ", "-"))
	}

	s.mu.Lock()
	replaced := false
	for i := range s.list {
		if strings.EqualFold(s.list[i].Name, vp.Name) {
			vp.CreatedAt = s.list[i].CreatedAt
			s.list[i] = vp
			replaced = true
			break
		}
	}
	if !replaced {
		s.list = append(s.list, vp)
	}
	snapshot := make([]SpeakerVoiceprint, len(s.list))
	copy(snapshot, s.list)
	s.mu.Unlock()
	return s.saveLocked(snapshot)
}

// Delete removes an enrolled speaker by name (case-insensitive). Returns true if removed.
func (s *VoiceprintStore) Delete(name string) (bool, error) {
	if s == nil {
		return false, nil
	}
	s.mu.Lock()
	filtered := make([]SpeakerVoiceprint, 0, len(s.list))
	removed := false
	for _, vp := range s.list {
		if strings.EqualFold(vp.Name, strings.TrimSpace(name)) {
			removed = true
			continue
		}
		filtered = append(filtered, vp)
	}
	s.list = filtered
	s.mu.Unlock()
	if !removed {
		return false, nil
	}
	return true, s.saveLocked(filtered)
}

func (s *VoiceprintStore) saveLocked(list []SpeakerVoiceprint) error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// SpeakerVerifier resolves microphone turn authority using enrolled voiceprints
// and the operator's three configurable authority levels:
//   - listen.authority (default when verification is off or no voiceprints enrolled)
//   - listen.speaker.unknown_authority ("drop", "external", "peer", or "operator")
//   - listen.speaker.known_authority ("operator", "peer", or "external"; per-speaker override supported)
type SpeakerVerifier struct {
	Store    *VoiceprintStore
	Embedder SpeakerEmbedder
}

// ResolveAuthority classifies wavBytes against enrolled voiceprints according to cfg.
// On any embedder error while verification is enabled, it fails closed to unknown_authority.
func (v *SpeakerVerifier) ResolveAuthority(ctx context.Context, wavBytes []byte, cfg core.ListenConfig) SpeakerMatch {
	defaultAuth := cfg.EffectiveAuthority()
	if v == nil || !cfg.Speaker.Enabled || v.Store == nil {
		return SpeakerMatch{Authority: defaultAuth}
	}
	prints := v.Store.List()
	if len(prints) == 0 {
		return SpeakerMatch{Authority: defaultAuth}
	}
	unknownAuth := cfg.Speaker.EffectiveUnknownAuthority()
	if v.Embedder == nil {
		log.Warn().Msg("listen speaker verification: embedder unavailable; failing closed to unknown_authority")
		return SpeakerMatch{Authority: unknownAuth, Drop: unknownAuth == "drop"}
	}
	emb, err := v.Embedder.Embed(ctx, wavBytes)
	if err != nil || len(emb) == 0 {
		log.Warn().Err(err).Msg("listen speaker verification: embedding failed; failing closed to unknown_authority")
		return SpeakerMatch{Authority: unknownAuth, Drop: unknownAuth == "drop"}
	}
	emb = l2Normalize(emb)

	var best SpeakerVoiceprint
	bestSim := -1.0
	for _, vp := range prints {
		if len(vp.Embedding) != len(emb) {
			continue
		}
		if sim := cosineSimilarity(emb, vp.Embedding); sim > bestSim {
			bestSim = sim
			best = vp
		}
	}
	threshold := cfg.Speaker.EffectiveMinSimilarity()
	if bestSim >= threshold {
		auth := normalizeKnownSpeakerAuthority(best.Authority, cfg.Speaker.EffectiveKnownAuthority())
		return SpeakerMatch{
			Authority:  auth,
			Speaker:    best.Name,
			Matched:    true,
			Similarity: bestSim,
		}
	}
	return SpeakerMatch{
		Authority:  unknownAuth,
		Matched:    false,
		Similarity: bestSim,
		Drop:       unknownAuth == "drop",
	}
}

// Enroll extracts embeddings from 1..N WAV clips, averages them into one L2-normalized
// centroid voiceprint, and persists it to Store.
func (v *SpeakerVerifier) Enroll(ctx context.Context, name, authority string, wavClips [][]byte) (SpeakerVoiceprint, error) {
	if v == nil || v.Store == nil || v.Embedder == nil {
		return SpeakerVoiceprint{}, fmt.Errorf("speaker verifier is not configured")
	}
	if len(wavClips) == 0 {
		return SpeakerVoiceprint{}, fmt.Errorf("at least one audio sample is required for enrollment")
	}
	var sum []float32
	count := 0
	for _, clip := range wavClips {
		emb, err := v.Embedder.Embed(ctx, clip)
		if err != nil {
			return SpeakerVoiceprint{}, fmt.Errorf("extract speaker embedding: %w", err)
		}
		emb = l2Normalize(emb)
		if len(emb) == 0 {
			continue
		}
		if sum == nil {
			sum = make([]float32, len(emb))
		}
		if len(emb) != len(sum) {
			return SpeakerVoiceprint{}, fmt.Errorf("inconsistent embedding dimensions (%d vs %d)", len(emb), len(sum))
		}
		for i := range emb {
			sum[i] += emb[i]
		}
		count++
	}
	if count == 0 || len(sum) == 0 {
		return SpeakerVoiceprint{}, fmt.Errorf("no valid speaker embeddings extracted")
	}
	vp := SpeakerVoiceprint{
		Name:        strings.TrimSpace(name),
		Authority:   normalizeOptionalAuthority(authority),
		Embedding:   l2Normalize(sum),
		SampleCount: count,
	}
	if err := v.Store.Upsert(vp); err != nil {
		return SpeakerVoiceprint{}, err
	}
	return vp, nil
}

// SherpaONNXEmbedder invokes a local sherpa-onnx speaker embedding CLI binary
// (--model=<onnx> --input=<wav>) that outputs a JSON float array or whitespace-separated floats.
type SherpaONNXEmbedder struct {
	BinaryPath string
	ModelPath  string
}

// Embed writes wavBytes to a transient temp file, invokes the local sherpa-onnx binary,
// and parses the returned embedding vector.
func (e *SherpaONNXEmbedder) Embed(ctx context.Context, wavBytes []byte) ([]float32, error) {
	if e == nil || strings.TrimSpace(e.BinaryPath) == "" || strings.TrimSpace(e.ModelPath) == "" {
		return nil, fmt.Errorf("sherpa-onnx speaker embedder binary or model path not configured")
	}
	if _, err := os.Stat(e.BinaryPath); err != nil {
		return nil, fmt.Errorf("speaker embedder binary unavailable: %w", err)
	}
	if _, err := os.Stat(e.ModelPath); err != nil {
		return nil, fmt.Errorf("speaker embedder model unavailable: %w", err)
	}
	dir, err := core.NewCaptureTempDir("speaker-id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	wavPath := filepath.Join(dir, "sample.wav")
	if err := os.WriteFile(wavPath, wavBytes, 0o600); err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(ctx, e.BinaryPath, "--model="+e.ModelPath, "--input="+wavPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("speaker embedder failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return parseEmbeddingOutput(string(out))
}

func parseEmbeddingOutput(raw string) ([]float32, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("empty embedding output")
	}
	if strings.HasPrefix(s, "[") {
		var vec []float32
		if err := json.Unmarshal([]byte(s), &vec); err == nil && len(vec) > 0 {
			return vec, nil
		}
	}
	fields := strings.Fields(s)
	vec := make([]float32, 0, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseFloat(strings.Trim(f, ",[]"), 32)
		if err == nil {
			vec = append(vec, float32(v))
		}
	}
	if len(vec) == 0 {
		return nil, fmt.Errorf("could not parse embedding vector from output")
	}
	return vec, nil
}

func normalizeKnownSpeakerAuthority(override, fallback string) string {
	if opt := normalizeOptionalAuthority(override); opt != "" {
		return opt
	}
	return fallback
}

func normalizeOptionalAuthority(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "operator", "peer", "external":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func l2Normalize(v []float32) []float32 {
	var sumSq float64
	for _, x := range v {
		sumSq += float64(x) * float64(x)
	}
	if sumSq == 0 {
		return v
	}
	inv := float32(1.0 / math.Sqrt(sumSq))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func cosineSimilarity(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}
