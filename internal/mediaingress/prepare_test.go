package mediaingress

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/voice"
)

func TestPrepare_ImageAttachmentCreatesCanonicalImagePart(t *testing.T) {
	result, err := Prepare(context.Background(), core.DefaultConfig(), "Describe this image.", []channel.MediaAttachment{{
		Type:        channel.MediaImage,
		Filename:    "scene.jpg",
		ContentType: "image/jpeg",
		Data:        []byte("image-bytes"),
	}})
	if err != nil {
		t.Fatalf("prepare image: %v", err)
	}
	if result.Content != "Describe this image." {
		t.Fatalf("content = %q", result.Content)
	}
	if len(result.Parts) != 2 {
		t.Fatalf("parts len = %d, want text + image", len(result.Parts))
	}
	if result.Parts[0].Type != llm.ContentPartText {
		t.Fatalf("first part = %#v", result.Parts[0])
	}
	image := result.Parts[1]
	if image.Type != llm.ContentPartImageBase64 || image.Name != "scene.jpg" || image.MediaType != "image/jpeg" {
		t.Fatalf("image part = %#v", image)
	}
	// The bytes are stored with the message and kept, so memory can describe the photo later: the
	// record must say persisted and name the message as the store.
	if image.Retention != llm.RetentionPersisted || image.Consent != llm.ConsentGranted ||
		!strings.HasPrefix(image.StorageRef, llm.MessageChannelStoragePrefix) {
		t.Fatalf("image policy = consent:%q retention:%q", image.Consent, image.Retention)
	}
}

func TestPrepare_DocumentAttachmentWithImageMIMECreatesCanonicalImagePart(t *testing.T) {
	result, err := Prepare(context.Background(), core.DefaultConfig(), "Describe this image.", []channel.MediaAttachment{{
		Type:        channel.MediaDocument,
		Filename:    "scene.jpeg",
		ContentType: "image/jpeg",
		Data:        []byte("image-bytes"),
	}})
	if err != nil {
		t.Fatalf("prepare document image: %v", err)
	}
	if result.Content != "Describe this image." {
		t.Fatalf("content = %q", result.Content)
	}
	if len(result.Parts) != 2 {
		t.Fatalf("parts len = %d, want text + image", len(result.Parts))
	}
	image := result.Parts[1]
	if image.Type != llm.ContentPartImageBase64 {
		t.Fatalf("document image type = %q, want %q; part = %#v", image.Type, llm.ContentPartImageBase64, image)
	}
	if image.Name != "scene.jpeg" || image.MediaType != "image/jpeg" {
		t.Fatalf("document image metadata = %#v", image)
	}
	if image.Retention != llm.RetentionPersisted || image.Consent != llm.ConsentGranted {
		t.Fatalf("document image policy = consent:%q retention:%q", image.Consent, image.Retention)
	}
}

func TestPrepare_ImageOnlyMessageUsesTextProjection(t *testing.T) {
	result, err := Prepare(context.Background(), core.DefaultConfig(), "", []channel.MediaAttachment{{
		Type:        channel.MediaImage,
		Filename:    "scene.jpg",
		ContentType: "image/jpeg",
		Data:        []byte("image-bytes"),
	}})
	if err != nil {
		t.Fatalf("prepare image: %v", err)
	}
	if result.Content != "[image: scene.jpg]" {
		t.Fatalf("content projection = %q", result.Content)
	}
	if len(result.Parts) != 1 {
		t.Fatalf("parts len = %d, want image only", len(result.Parts))
	}
}

func TestPrepare_MetadataOnlyImageKeepsCanonicalReference(t *testing.T) {
	result, err := Prepare(context.Background(), core.DefaultConfig(), "", []channel.MediaAttachment{{
		Type:        channel.MediaImage,
		Filename:    "telegram-photo.jpg",
		ContentType: "image/jpeg",
		TransportID: "telegram-file-id",
	}})
	if err != nil {
		t.Fatalf("prepare metadata-only image: %v", err)
	}
	if result.Content != "[file: telegram-photo.jpg]" {
		t.Fatalf("content projection = %q", result.Content)
	}
	if len(result.Parts) != 1 {
		t.Fatalf("parts len = %d, want reference only", len(result.Parts))
	}
	image := result.Parts[0]
	if image.Type != llm.ContentPartFileRef || image.StorageRef == "" {
		t.Fatalf("metadata image part = %#v", image)
	}
	if image.MediaType != "image/jpeg" || image.Retention != llm.RetentionEphemeral {
		t.Fatalf("metadata image policy = media:%q retention:%q", image.MediaType, image.Retention)
	}
}

func TestAudioFormatDetectsOggSignatureWhenTelegramMetadataIsGeneric(t *testing.T) {
	item := channel.MediaAttachment{
		Type:        channel.MediaAudio,
		Filename:    "voice.ogg",
		ContentType: "",
		Data:        []byte("OggS\x00\x02telegram-opus-bytes"),
	}
	if got := audioFormat(item); got != voice.AudioOgg {
		t.Fatalf("audioFormat = %q, want %q", got, voice.AudioOgg)
	}
}

func TestAudioFormatDetectsWAVSignature(t *testing.T) {
	item := channel.MediaAttachment{
		Type:        channel.MediaAudio,
		Filename:    "voice",
		ContentType: "",
		Data:        []byte("RIFFxxxxWAVEfmt "),
	}
	if got := audioFormat(item); got != voice.AudioWav {
		t.Fatalf("audioFormat = %q, want %q", got, voice.AudioWav)
	}
}
