package llm

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

// WHY THESE TESTS EXIST. A live agent could not say whether it can see photos: nothing in its context
// told him, so he guessed. The answer is a runtime fact (llama-server reports it at /props, and
// changes it when restarted with or without --mmproj), so the engine reads it and the agent is told.

func propsBody(vision bool) string {
	if vision {
		return `{"modalities":{"vision":true,"audio":false}}`
	}
	return `{"modalities":{"vision":false,"audio":false}}`
}

func TestImageSupport_ReadsTheServerModalities(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusOK, propsBody(true)}}}
	svc := llamaService(t, ProviderBehavior{}, stub)

	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesReadDirectly {
		t.Fatalf("a server that reports vision must read images directly; got %q", got)
	}
}

func TestImageSupport_ServerWithoutVisionGetsTheNoteAtOnce(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{
		{http.StatusOK, propsBody(false)},
		{http.StatusOK, llamaOK},
	}}
	svc := llamaService(t, ProviderBehavior{}, stub)

	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesNotRead {
		t.Fatalf("a server without vision and no vision route cannot read images; got %q", got)
	}
	// The server already said no, so the image goes as a note without a doomed first call.
	if _, err := svc.Complete(context.Background(), imageRequest()); err != nil {
		t.Fatal(err)
	}
	if len(stub.bodies) != 1 {
		t.Fatalf("chat requests = %d, want 1", len(stub.bodies))
	}
	assertImageBecameNote(t, stub.bodies[0])
}

func TestImageSupport_TextOnlyRouteWithAVisionRouteIsDescribed(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusOK, llamaOK}}}
	svc := llamaService(t, ProviderBehavior{RejectImageContent: true}, stub)
	svc.multimodal = core.MultimodalConfig{VisionEnabled: true, AutoDescribeImages: true, VisionModel: "vision/v"}

	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesDescribed {
		t.Fatalf("got %q, want images described by the vision route", got)
	}
}

func TestImageSupport_UnreachableServerIsUnknown(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusNotFound, `not found`}}}
	svc := llamaService(t, ProviderBehavior{}, stub)

	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesUnknown {
		t.Fatalf("no answer from the server must not be reported as a capability; got %q", got)
	}
}

// A live server was restarted with --mmproj after it had rejected a photo. The old "no" must
// not outlive the restart: the next check after the interval reads the server again.
func TestImageSupport_ARejectionIsRecheckedAfterTheInterval(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusOK, propsBody(true)}}}
	svc := llamaService(t, ProviderBehavior{}, stub)
	client := svc.providers["llama-cpp"]
	client.images.markRejected()

	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesNotRead {
		t.Fatalf("a fresh rejection stands until the interval passes; got %q", got)
	}
	client.images.checkedAt = time.Now().Add(-imageProbeInterval - time.Second)
	if got := svc.ImageSupport(context.Background(), "llama-cpp/qwen"); got != ImagesReadDirectly {
		t.Fatalf("after the interval the server's own answer wins; got %q", got)
	}
	if !strings.HasSuffix(stub.lastURL, "/props") {
		t.Fatalf("the check must read /props; last URL %q", stub.lastURL)
	}
}

// A server without /props (Ollama, LM Studio) must not be asked again on every turn: a failed
// check also waits out the interval.
func TestImageSupport_AFailedCheckIsNotRepeatedEachTurn(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusNotFound, `not found`}}}
	svc := llamaService(t, ProviderBehavior{}, stub)

	svc.ImageSupport(context.Background(), "llama-cpp/qwen")
	svc.ImageSupport(context.Background(), "llama-cpp/qwen")
	if stub.calls != 1 {
		t.Fatalf("probe requests = %d, want 1 within the interval", stub.calls)
	}
}

// Idle curation describes the principal's stored photos in bulk. It must use the maintenance
// model when that reads images; else a vision model only with the consent the turn path needs
// (vision_enabled and auto_describe_images) and only when it is local, so stored photos never go
// to a hosted route; else no model, with the reason.
func TestImageDescriptionModel_PicksALocalModelThatReadsImagesUnderConsent(t *testing.T) {
	ctx := context.Background()
	reads := llamaService(t, ProviderBehavior{}, &sequencedHTTP{responses: []scriptedResponse{{http.StatusOK, propsBody(true)}}})
	if m, ok, _ := reads.ImageDescriptionModel(ctx); !ok || m != "llama-cpp/qwen" {
		t.Fatalf("a maintenance model that reads images: got %q %v", m, ok)
	}

	textOnly := llamaService(t, ProviderBehavior{RejectImageContent: true}, &sequencedHTTP{})
	withVision := func(local bool) {
		c, err := NewClientWithHTTP(&Provider{Name: "vision", URL: "http://vision", Format: FormatOpenAI, IsLocal: local}, &sequencedHTTP{})
		if err != nil {
			t.Fatal(err)
		}
		textOnly.providers["vision"] = c
	}
	consent := core.MultimodalConfig{VisionEnabled: true, AutoDescribeImages: true, VisionModel: "vision/v"}

	withVision(true)
	textOnly.multimodal = consent
	if m, ok, _ := textOnly.ImageDescriptionModel(ctx); !ok || m != "vision/v" {
		t.Fatalf("a local vision model with consent: got %q %v", m, ok)
	}

	textOnly.multimodal = core.MultimodalConfig{VisionEnabled: true, VisionModel: "vision/v"}
	if _, ok, reason := textOnly.ImageDescriptionModel(ctx); ok || !strings.Contains(reason, "not enabled") {
		t.Fatalf("auto_describe_images off: got ok=%v reason %q", ok, reason)
	}

	withVision(false)
	textOnly.multimodal = consent
	if _, ok, reason := textOnly.ImageDescriptionModel(ctx); ok || !strings.Contains(reason, "not local") {
		t.Fatalf("a hosted vision model: got ok=%v reason %q", ok, reason)
	}
}
