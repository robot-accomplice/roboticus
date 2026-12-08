package llm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// WHY THESE TESTS EXIST. A live instance (2026-12-07) received a photo while its llama-server ran without
// --mmproj. Each call answered 500 "image input is not supported", the 500s opened the circuit
// breaker on the only route, and the photo stayed in session history, so every later turn failed
// the same way. A route that cannot read an image must still answer: the image becomes a short
// note, and the model tells the operator it cannot see the photo.

const llamaImageRejection = `{"error":{"code":500,"message":"image input is not supported - hint: if this is unexpected, you may need to provide the mmproj","type":"server_error"}}`

// sequencedHTTP answers each request with the next scripted response and records the bodies.
type sequencedHTTP struct {
	responses []scriptedResponse
	bodies    []string
	lastURL   string
	calls     int
}

type scriptedResponse struct {
	status int
	body   string
}

func (m *sequencedHTTP) Do(r *http.Request) (*http.Response, error) {
	m.lastURL = r.URL.String()
	m.calls++
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		m.bodies = append(m.bodies, string(b))
	}
	next := m.responses[0]
	if len(m.responses) > 1 {
		m.responses = m.responses[1:]
	}
	return &http.Response{
		StatusCode: next.status,
		Body:       io.NopCloser(strings.NewReader(next.body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}, nil
}

const llamaOK = `{"id":"ok","model":"qwen","choices":[{"message":{"content":"I cannot see the photo."},"finish_reason":"stop"}],"usage":{}}`

func imageRequest() *Request {
	return &Request{Messages: []Message{{
		Role:         "user",
		ContentParts: []ContentPart{TextPart("What colour is this?"), ImageBase64Part(MediaTypeImageJPEG, "YWJj")},
	}}}
}

func llamaService(t *testing.T, behavior ProviderBehavior, stub *sequencedHTTP) *Service {
	t.Helper()
	client, err := NewClientWithHTTP(&Provider{
		Name: "llama-cpp", URL: "http://llama", Format: FormatOpenAI, IsLocal: true, Behavior: behavior,
	}, stub)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{Primary: "llama-cpp/qwen"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.providers["llama-cpp"] = client
	return svc
}

func assertImageBecameNote(t *testing.T, body string) {
	t.Helper()
	if strings.Contains(body, `"image_url"`) {
		t.Fatalf("the request still carries the image: %s", body)
	}
	if !strings.Contains(body, imageNotShownNote) || !strings.Contains(body, "What colour is this?") {
		t.Fatalf("the request must keep the text and say the image was not shown: %s", body)
	}
}

func TestService_Complete_RouteThatRejectsAnImageAnswersWithANote(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{
		{http.StatusInternalServerError, llamaImageRejection},
		{http.StatusOK, llamaOK},
	}}
	svc := llamaService(t, ProviderBehavior{}, stub)

	resp, err := svc.Complete(context.Background(), imageRequest())
	if err != nil {
		t.Fatalf("a route that cannot read images must still answer: %v", err)
	}
	if resp.Content != "I cannot see the photo." {
		t.Fatalf("reply = %q", resp.Content)
	}
	if len(stub.bodies) != 2 {
		t.Fatalf("requests = %d, want the rejected call and one retry", len(stub.bodies))
	}
	assertImageBecameNote(t, stub.bodies[1])

	// The image stays in session history, so the next turn sends it again. The route already
	// said it cannot read images: send the note at once, not another doomed call.
	if _, err := svc.Complete(context.Background(), imageRequest()); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	if len(stub.bodies) != 3 {
		t.Fatalf("requests = %d, want one more call for the second turn", len(stub.bodies))
	}
	assertImageBecameNote(t, stub.bodies[2])
}

func TestService_Complete_TextOnlyRouteWithoutVisionGetsANote(t *testing.T) {
	stub := &sequencedHTTP{responses: []scriptedResponse{{http.StatusOK, llamaOK}}}
	svc := llamaService(t, ProviderBehavior{RejectImageContent: true}, stub)

	if _, err := svc.Complete(context.Background(), imageRequest()); err != nil {
		t.Fatalf("a configured text-only route without vision must still answer: %v", err)
	}
	if len(stub.bodies) != 1 {
		t.Fatalf("requests = %d, want 1", len(stub.bodies))
	}
	assertImageBecameNote(t, stub.bodies[0])
}
