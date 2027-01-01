package listen

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

type stubEmbedder struct {
	vec []float32
	err error
}

func (s stubEmbedder) Embed(_ context.Context, _ []byte) ([]float32, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.vec, nil
}

func TestSpeakerVerifier_ThreeTierAuthorityControls(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "voiceprints.json")
	store, err := NewVoiceprintStore(storePath)
	if err != nil {
		t.Fatalf("NewVoiceprintStore: %v", err)
	}

	// Enroll Jon (no per-speaker override -> uses known_authority) and Guest (override = "peer").
	jonVerifier := &SpeakerVerifier{Store: store, Embedder: stubEmbedder{vec: []float32{1, 0, 0}}}
	if _, err := jonVerifier.Enroll(context.Background(), "Jon", "", [][]byte{[]byte("wav1"), []byte("wav2")}); err != nil {
		t.Fatalf("Enroll Jon: %v", err)
	}
	guestVerifier := &SpeakerVerifier{Store: store, Embedder: stubEmbedder{vec: []float32{0, 1, 0}}}
	if _, err := guestVerifier.Enroll(context.Background(), "Guest", "peer", [][]byte{[]byte("wav3")}); err != nil {
		t.Fatalf("Enroll Guest: %v", err)
	}

	// Reload from disk to verify atomic persistence.
	reloaded, err := NewVoiceprintStore(storePath)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	if len(reloaded.List()) != 2 {
		t.Fatalf("reloaded voiceprints = %d, want 2", len(reloaded.List()))
	}

	// 1. Disabled -> falls back to default listen.authority ("peer").
	cfgDisabled := core.ListenConfig{
		Authority: "peer",
		Speaker:   core.ListenSpeakerConfig{Enabled: false, KnownAuthority: "operator", UnknownAuthority: "drop"},
	}
	m := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{vec: []float32{1, 0, 0}}}).ResolveAuthority(context.Background(), []byte("w"), cfgDisabled)
	if m.Authority != "peer" || m.Drop {
		t.Fatalf("disabled verification = %+v, want default authority peer", m)
	}

	// 2. Enabled + matched Jon -> uses known_authority ("operator").
	cfgEnabled := core.ListenConfig{
		Authority: "external",
		Speaker: core.ListenSpeakerConfig{
			Enabled:          true,
			KnownAuthority:   "operator",
			UnknownAuthority: "drop",
			MinSimilarity:    0.72,
		},
	}
	mJon := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{vec: []float32{0.98, 0.05, 0}}}).ResolveAuthority(context.Background(), []byte("w"), cfgEnabled)
	if !mJon.Matched || mJon.Speaker != "Jon" || mJon.Authority != "operator" || mJon.Drop {
		t.Fatalf("matched Jon = %+v, want operator", mJon)
	}

	// 3. Enabled + matched Guest -> honors per-speaker override ("peer").
	mGuest := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{vec: []float32{0.05, 0.99, 0}}}).ResolveAuthority(context.Background(), []byte("w"), cfgEnabled)
	if !mGuest.Matched || mGuest.Speaker != "Guest" || mGuest.Authority != "peer" || mGuest.Drop {
		t.Fatalf("matched Guest = %+v, want per-speaker peer override", mGuest)
	}

	// 4. Enabled + unknown speaker with unknown_authority="drop" -> drops cleanly.
	mUnknownDrop := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{vec: []float32{0, 0, 1}}}).ResolveAuthority(context.Background(), []byte("w"), cfgEnabled)
	if mUnknownDrop.Matched || !mUnknownDrop.Drop || mUnknownDrop.Authority != "drop" {
		t.Fatalf("unknown drop = %+v, want Drop=true", mUnknownDrop)
	}

	// 5. Enabled + unknown speaker with unknown_authority="external" -> chat-only external.
	cfgUnknownExt := cfgEnabled
	cfgUnknownExt.Speaker.UnknownAuthority = "external"
	mUnknownExt := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{vec: []float32{0, 0, 1}}}).ResolveAuthority(context.Background(), []byte("w"), cfgUnknownExt)
	if mUnknownExt.Matched || mUnknownExt.Drop || mUnknownExt.Authority != "external" {
		t.Fatalf("unknown external = %+v, want external without drop", mUnknownExt)
	}

	// 6. Embedder failure while enabled -> fails closed to unknown_authority (never escalates).
	mFail := (&SpeakerVerifier{Store: reloaded, Embedder: stubEmbedder{err: errors.New("boom")}}).ResolveAuthority(context.Background(), []byte("w"), cfgUnknownExt)
	if mFail.Matched || mFail.Authority != "external" {
		t.Fatalf("embedder failure must fail closed to external, got %+v", mFail)
	}
}
