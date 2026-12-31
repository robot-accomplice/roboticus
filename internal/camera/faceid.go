package camera

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultFaceMinSimilarity is OpenCV SFace's official cosine similarity threshold
// for same-person verification (cosine >= 0.363).
const DefaultFaceMinSimilarity = 0.363

// Faceprint stores one known person's L2-normalized 128-D SFace embedding centroid.
type Faceprint struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Embedding   []float32 `json:"embedding"`
	Thumbnail   string    `json:"thumbnail,omitempty"`
	SampleCount int       `json:"sample_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DetectedFace is one face returned by the local YuNet + SFace sidecar.
// Box coordinates [x, y, w, h] are normalized to [0, 1] relative to the frame.
type DetectedFace struct {
	Box        [4]float64 `json:"box"`
	Confidence float64    `json:"confidence"`
	Embedding  []float32  `json:"embedding"`
}

// RecognizedFace pairs a detected face with its matched identity (if any) and gaze vector.
type RecognizedFace struct {
	Name       string     `json:"name"`
	Matched    bool       `json:"matched"`
	Similarity float64    `json:"similarity"`
	Confidence float64    `json:"confidence"`
	Box        [4]float64 `json:"box"`
	GazeX      float64    `json:"gaze_x"`
	GazeY      float64    `json:"gaze_y"`
}

// FaceEmbedder extracts detected faces and 128-D embeddings from a JPEG frame.
type FaceEmbedder interface {
	DetectAndEmbed(ctx context.Context, jpegBytes []byte) ([]DetectedFace, error)
}

// FaceprintStore persists enrolled faceprints atomically in a JSON file.
type FaceprintStore struct {
	path string
	mu   sync.RWMutex
	list []Faceprint
}

// NewFaceprintStore opens or initializes a faceprint store at path.
func NewFaceprintStore(path string) (*FaceprintStore, error) {
	s := &FaceprintStore{path: path}
	if err := s.Load(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

// Load refreshes faceprints from disk.
func (s *FaceprintStore) Load() error {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var loaded []Faceprint
	if err := json.Unmarshal(data, &loaded); err != nil {
		return fmt.Errorf("parse faceprints: %w", err)
	}
	s.mu.Lock()
	s.list = loaded
	s.mu.Unlock()
	return nil
}

// List returns a snapshot of all known faceprints.
func (s *FaceprintStore) List() []Faceprint {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make([]Faceprint, len(s.list))
	copy(out, s.list)
	s.mu.RUnlock()
	return out
}

// Upsert adds a new faceprint or merges a new sample into an existing person's
// centroid (weighted average) so enrolling multiple angles improves accuracy.
func (s *FaceprintStore) Upsert(name string, embedding []float32) (Faceprint, error) {
	return s.UpsertWithThumbnail(name, embedding, "")
}

// UpsertWithThumbnail adds or merges a faceprint and stores a cropped face
// thumbnail data URI when provided (preserving any existing thumbnail if empty).
func (s *FaceprintStore) UpsertWithThumbnail(name string, embedding []float32, thumbnail string) (Faceprint, error) {
	if s == nil {
		return Faceprint{}, fmt.Errorf("faceprint store is nil")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Faceprint{}, fmt.Errorf("person name is required")
	}
	if len(embedding) == 0 {
		return Faceprint{}, fmt.Errorf("face embedding is empty")
	}
	norm := l2Norm32(embedding)
	now := time.Now().UTC()

	s.mu.Lock()
	var result Faceprint
	updated := false
	for i := range s.list {
		if strings.EqualFold(s.list[i].Name, name) && len(s.list[i].Embedding) == len(norm) {
			n := float32(s.list[i].SampleCount)
			if n < 1 {
				n = 1
			}
			merged := make([]float32, len(norm))
			for j := range norm {
				merged[j] = (s.list[i].Embedding[j]*n + norm[j]) / (n + 1)
			}
			s.list[i].Embedding = l2Norm32(merged)
			if thumbnail != "" {
				s.list[i].Thumbnail = thumbnail
			}
			s.list[i].SampleCount = int(n) + 1
			s.list[i].UpdatedAt = now
			result = s.list[i]
			updated = true
			break
		}
	}
	if !updated {
		result = Faceprint{
			ID:          strings.ToLower(strings.ReplaceAll(name, " ", "-")),
			Name:        name,
			Embedding:   norm,
			Thumbnail:   thumbnail,
			SampleCount: 1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		s.list = append(s.list, result)
	}
	snapshot := make([]Faceprint, len(s.list))
	copy(snapshot, s.list)
	s.mu.Unlock()
	if err := s.saveLocked(snapshot); err != nil {
		return Faceprint{}, err
	}
	return result, nil
}

// Delete removes a known person by case-insensitive name.
func (s *FaceprintStore) Delete(name string) (bool, error) {
	if s == nil {
		return false, nil
	}
	s.mu.Lock()
	filtered := make([]Faceprint, 0, len(s.list))
	removed := false
	for _, fp := range s.list {
		if strings.EqualFold(fp.Name, strings.TrimSpace(name)) {
			removed = true
			continue
		}
		filtered = append(filtered, fp)
	}
	s.list = filtered
	s.mu.Unlock()
	if !removed {
		return false, nil
	}
	return true, s.saveLocked(filtered)
}

func (s *FaceprintStore) saveLocked(list []Faceprint) error {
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

// FaceRecognizer runs local face detection + embedding matching against FaceprintStore.
type FaceRecognizer struct {
	Store         *FaceprintStore
	Embedder      FaceEmbedder
	MinSimilarity float64
}

func (r *FaceRecognizer) minSim() float64 {
	if r != nil && r.MinSimilarity > 0 && r.MinSimilarity <= 1.0 {
		return r.MinSimilarity
	}
	return DefaultFaceMinSimilarity
}

// Recognize detects faces in jpegBytes and labels each against enrolled Faceprints.
func (r *FaceRecognizer) Recognize(ctx context.Context, jpegBytes []byte) ([]RecognizedFace, error) {
	if r == nil || r.Embedder == nil {
		return nil, fmt.Errorf("face recognizer embedder is unavailable")
	}
	detected, err := r.Embedder.DetectAndEmbed(ctx, jpegBytes)
	if err != nil {
		return nil, err
	}
	var known []Faceprint
	if r.Store != nil {
		known = r.Store.List()
	}
	thresh := r.minSim()
	out := make([]RecognizedFace, 0, len(detected))
	for _, f := range detected {
		emb := l2Norm32(f.Embedding)
		bestName := ""
		bestSim := -1.0
		for _, fp := range known {
			if len(fp.Embedding) != len(emb) || len(emb) == 0 {
				continue
			}
			if sim := dot32(emb, fp.Embedding); sim > bestSim {
				bestSim = sim
				bestName = fp.Name
			}
		}
		matched := bestSim >= thresh && bestName != ""
		cx := f.Box[0] + f.Box[2]*0.5
		cy := f.Box[1] + f.Box[3]*0.5
		gazeX := clampUnit(-(cx*2.0 - 1.0))
		gazeY := clampUnit(cy*2.0 - 1.0)
		label := "Unknown"
		if matched {
			label = bestName
		}
		out = append(out, RecognizedFace{
			Name:       label,
			Matched:    matched,
			Similarity: bestSim,
			Confidence: f.Confidence,
			Box:        f.Box,
			GazeX:      gazeX,
			GazeY:      gazeY,
		})
	}
	return out, nil
}

// EnrollFromJPEG detects the largest face in jpegBytes and stores/merges its faceprint under name.
func (r *FaceRecognizer) EnrollFromJPEG(ctx context.Context, name string, jpegBytes []byte) (Faceprint, error) {
	return r.EnrollFaceAtBox(ctx, name, jpegBytes, nil)
}

// EnrollFaceAtBox detects faces in jpegBytes and enrolls the face closest to
// targetBox (normalized [x, y, w, h]), supporting multi-person scenes. When
// targetBox is nil, it selects the largest detected face.
func (r *FaceRecognizer) EnrollFaceAtBox(ctx context.Context, name string, jpegBytes []byte, targetBox *[4]float64) (Faceprint, error) {
	if r == nil || r.Embedder == nil || r.Store == nil {
		return Faceprint{}, fmt.Errorf("face recognizer is not configured")
	}
	detected, err := r.Embedder.DetectAndEmbed(ctx, jpegBytes)
	if err != nil {
		return Faceprint{}, err
	}
	if len(detected) == 0 {
		return Faceprint{}, fmt.Errorf("no face detected in current camera frame")
	}
	best := detected[0]
	if targetBox != nil {
		tx := targetBox[0] + targetBox[2]*0.5
		ty := targetBox[1] + targetBox[3]*0.5
		bestDist := math.MaxFloat64
		for _, f := range detected {
			fx := f.Box[0] + f.Box[2]*0.5
			fy := f.Box[1] + f.Box[3]*0.5
			d := (fx-tx)*(fx-tx) + (fy-ty)*(fy-ty)
			if d < bestDist {
				bestDist = d
				best = f
			}
		}
	} else {
		bestArea := best.Box[2] * best.Box[3]
		for _, f := range detected[1:] {
			if area := f.Box[2] * f.Box[3]; area > bestArea {
				best = f
				bestArea = area
			}
		}
	}
	thumb := cropFaceThumbnailDataURI(jpegBytes, best.Box)
	return r.Store.UpsertWithThumbnail(name, best.Embedding, thumb)
}

// HTTPFaceEmbedder calls the local loopback YuNet + SFace HTTP sidecar.
type HTTPFaceEmbedder struct {
	BaseURL string
	Client  *http.Client
}

// DetectAndEmbed sends raw JPEG bytes to POST /detect and decodes detected faces.
func (h *HTTPFaceEmbedder) DetectAndEmbed(ctx context.Context, jpegBytes []byte) ([]DetectedFace, error) {
	if h == nil || strings.TrimSpace(h.BaseURL) == "" {
		return nil, fmt.Errorf("face embedder URL is empty")
	}
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.BaseURL, "/")+"/detect", bytes.NewReader(jpegBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "image/jpeg")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("face sidecar HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Faces []DetectedFace `json:"faces"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Faces, nil
}

func l2Norm32(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := float32(1.0 / math.Sqrt(sum))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func dot32(a, b []float32) float64 {
	var d float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
	}
	return d
}
