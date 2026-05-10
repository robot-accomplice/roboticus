package llm

import "testing"

func TestTextPart(t *testing.T) {
	p := TextPart("hello")
	if p.Type != "text" {
		t.Errorf("type = %s, want text", p.Type)
	}
	if p.Text != "hello" {
		t.Errorf("text = %s", p.Text)
	}
}

func TestImageURLPart(t *testing.T) {
	p := ImageURLPart("https://example.com/img.png")
	if p.Type != "image_url" {
		t.Errorf("type = %s, want image_url", p.Type)
	}
	if p.URL != "https://example.com/img.png" {
		t.Errorf("url = %s", p.URL)
	}
	if p.Detail != "auto" {
		t.Errorf("detail = %s, want auto", p.Detail)
	}
}

func TestImageBase64Part(t *testing.T) {
	p := ImageBase64Part("image/png", "iVBOR...")
	if p.Type != "image_base64" {
		t.Errorf("type = %s, want image_base64", p.Type)
	}
	if p.MediaType != "image/png" {
		t.Errorf("media_type = %s", p.MediaType)
	}
}

func TestIsMultimodal(t *testing.T) {
	if IsMultimodal([]ContentPart{TextPart("hello")}) {
		t.Error("text-only should not be multimodal")
	}
	if !IsMultimodal([]ContentPart{TextPart("hello"), ImageURLPart("http://img")}) {
		t.Error("text+image should be multimodal")
	}
	if IsMultimodal(nil) {
		t.Error("nil should not be multimodal")
	}
}

func TestValidateContentParts_RequiresTypedMediaEvidence(t *testing.T) {
	err := ValidateContentParts([]ContentPart{{Type: ContentPartCameraFrame, Consent: ConsentGranted, Retention: RetentionEphemeral}})
	if err == nil {
		t.Fatal("expected camera frame without reference to fail validation")
	}

	parts := []ContentPart{{
		Type:       ContentPartCameraFrame,
		Name:       "front-camera-frame",
		MediaType:  "image/jpeg",
		StorageRef: "media://capture/frame-1",
		Source:     "camera",
		Provenance: "agent_captured",
		Consent:    ConsentGranted,
		Retention:  RetentionEphemeral,
	}}
	if err := ValidateContentParts(parts); err != nil {
		t.Fatalf("ValidateContentParts: %v", err)
	}
}

func TestContentPartsJSONRoundTripPreservesCanonicalMetadata(t *testing.T) {
	parts := []ContentPart{
		TextPart("review this"),
		{
			Type:       ContentPartFileRef,
			Name:       "brief.pdf",
			MediaType:  "application/pdf",
			StorageRef: "media://upload/brief",
			Source:     "upload",
			Provenance: "user_supplied",
			Consent:    ConsentGranted,
			Retention:  RetentionPersisted,
		},
	}
	raw, err := MarshalContentPartsJSON(parts)
	if err != nil {
		t.Fatalf("MarshalContentPartsJSON: %v", err)
	}
	got, err := UnmarshalContentPartsJSON(raw)
	if err != nil {
		t.Fatalf("UnmarshalContentPartsJSON: %v", err)
	}
	if len(got) != len(parts) {
		t.Fatalf("parts = %d, want %d", len(got), len(parts))
	}
	if got[1].StorageRef != "media://upload/brief" || got[1].Retention != RetentionPersisted {
		t.Fatalf("metadata not preserved: %#v", got[1])
	}
}

func TestContentPartsTextProjectionDoesNotClaimInterpretation(t *testing.T) {
	got := ContentPartsTextProjection([]ContentPart{
		TextPart("see attached"),
		{Type: ContentPartImageURL, URL: "https://example.com/a.png"},
	})
	want := "see attached\n[image url: https://example.com/a.png]"
	if got != want {
		t.Fatalf("projection = %q, want %q", got, want)
	}
}

func TestContentPartsTextProjectionUsesAudioTranscriptWhenPresent(t *testing.T) {
	got := ContentPartsTextProjection([]ContentPart{
		{Type: ContentPartAudioRef, Name: "spoken.wav", StorageRef: "media://voice/1", Text: "Audio transcript: hello"},
	})
	if got != "Audio transcript: hello" {
		t.Fatalf("projection = %q", got)
	}
}
