// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestService_Complete_AutoDescribesImagesBeforeTextOnlyRoute(t *testing.T) {
	deepSeekHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"deepseek-ok","model":"deepseek-v4-flash","choices":[{"message":{"content":"The image evidence describes a red mug on a desk."},"finish_reason":"stop"}],"usage":{}}`,
	}
	visionHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"vision-ok","model":"gpt-4o-mini","choices":[{"message":{"content":"A red mug sits on a wooden desk."},"finish_reason":"stop"}],"usage":{}}`,
	}
	deepSeekClient, _ := NewClientWithHTTP(&Provider{
		Name:   "deepseek",
		URL:    "http://deepseek",
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectImageContent: true,
		},
	}, deepSeekHTTP)
	visionClient, _ := NewClientWithHTTP(&Provider{
		Name: "vision", URL: "http://vision", Format: FormatOpenAI,
	}, visionHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "deepseek/deepseek-v4-flash",
		Multimodal: core.MultimodalConfig{
			VisionEnabled:      true,
			AutoDescribeImages: true,
			VisionModel:        "vision/gpt-4o-mini",
		},
	}, nil)
	svc.providers["deepseek"] = deepSeekClient
	svc.providers["vision"] = visionClient

	resp, err := svc.Complete(context.Background(), &Request{
		Messages: []Message{{
			Role: "user",
			ContentParts: []ContentPart{
				TextPart("What is visible here?"),
				ImageBase64Part(MediaTypeImageJPEG, "YWJj"),
			},
		}},
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want vision preprocessing then text-only answer", err)
	}
	if resp.Content != "The image evidence describes a red mug on a desk." {
		t.Fatalf("response = %q", resp.Content)
	}
	if len(visionHTTP.bodies) != 1 {
		t.Fatalf("vision requests = %d, want 1", len(visionHTTP.bodies))
	}
	if !strings.Contains(visionHTTP.bodies[0], `"image_url"`) {
		t.Fatalf("vision request did not receive image evidence: %s", visionHTTP.bodies[0])
	}
	if len(deepSeekHTTP.bodies) != 1 {
		t.Fatalf("deepseek requests = %d, want 1", len(deepSeekHTTP.bodies))
	}
	if strings.Contains(deepSeekHTTP.bodies[0], `"image_url"`) {
		t.Fatalf("text-only downstream request still contains image payload: %s", deepSeekHTTP.bodies[0])
	}
	var downstream struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(deepSeekHTTP.bodies[0]), &downstream); err != nil {
		t.Fatalf("downstream request JSON: %v", err)
	}
	encoded, _ := json.Marshal(downstream.Messages)
	body := string(encoded)
	for _, want := range []string{
		"Runtime vision evidence",
		"authoritative for this turn",
		"Use this evidence as the visible content of the attached image",
		"A red mug sits on a wooden desk.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("downstream request missing %q in generated vision evidence: %s", want, deepSeekHTTP.bodies[0])
		}
	}
	if strings.Contains(body, "no image was attached") {
		t.Fatalf("downstream request missing generated vision evidence: %s", deepSeekHTTP.bodies[0])
	}
}

func TestService_Complete_ReusesVisionEvidenceWithinSameTurn(t *testing.T) {
	deepSeekHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"deepseek-ok","model":"deepseek-v4-pro","choices":[{"message":{"content":"The image evidence describes kayakers between limestone cliffs."},"finish_reason":"stop"}],"usage":{}}`,
	}
	visionHTTP := &recordingHTTP{
		statusCode: http.StatusOK,
		body:       `{"id":"vision-ok","model":"gemma3:4b-it-qat","choices":[{"message":{"content":"Two adults paddle a kayak on green-blue water between misty limestone cliffs."},"finish_reason":"stop"}],"usage":{}}`,
	}
	deepSeekClient, _ := NewClientWithHTTP(&Provider{
		Name:   "deepseek",
		URL:    "http://deepseek",
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectImageContent: true,
		},
	}, deepSeekHTTP)
	visionClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, visionHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "deepseek/deepseek-v4-pro",
		Multimodal: core.MultimodalConfig{
			VisionEnabled:      true,
			AutoDescribeImages: true,
			VisionModel:        "ollama/gemma3:4b-it-qat",
		},
	}, nil)
	svc.providers["deepseek"] = deepSeekClient
	svc.providers["ollama"] = visionClient

	ctx := core.WithTurnID(context.Background(), "turn-media-1")
	image := ImageBase64Part(MediaTypeImageJPEG, "a2F5YWstcGhvdG8=")
	for _, content := range []string{
		"What is visible in this photo?",
		"Verify the visible scene using the same photo.",
	} {
		resp, err := svc.Complete(ctx, &Request{
			Messages: []Message{{
				Role:         "user",
				ContentParts: []ContentPart{TextPart(content), image},
			}},
		})
		if err != nil {
			t.Fatalf("Complete(%q) err = %v", content, err)
		}
		if resp.Content == "" {
			t.Fatalf("Complete(%q) returned empty content", content)
		}
	}
	if len(deepSeekHTTP.bodies) != 2 {
		t.Fatalf("deepseek requests = %d, want 2 final route calls", len(deepSeekHTTP.bodies))
	}
	if len(visionHTTP.bodies) != 1 {
		t.Fatalf("vision preprocessing requests = %d, want 1 turn-scoped image interpretation", len(visionHTTP.bodies))
	}
}

func TestService_Complete_NoEscalateToolIncompatibleModelStripsToolsAndStillCallsTarget(t *testing.T) {
	ollamaHTTP := &recordingHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"phi4-reasoning:14b","choices":[{"message":{"content":"measured response"},"finish_reason":"stop"}],"usage":{}}`,
	}
	ollamaClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, ollamaHTTP)
	svc, _ := NewService(ServiceConfig{
		Primary:       "ollama/phi4-reasoning:14b",
		ToolBlocklist: []string{"phi4-reasoning"},
	}, nil)
	svc.providers["ollama"] = ollamaClient

	resp, err := svc.Complete(context.Background(), &Request{
		Model:      "ollama/phi4-reasoning:14b",
		Messages:   []Message{{Role: "user", Content: "test"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "list_tools"}}},
		NoEscalate: true,
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want measured target call", err)
	}
	if resp.Content != "measured response" {
		t.Fatalf("response = %q, want measured response", resp.Content)
	}
	if len(ollamaHTTP.requests) != 1 {
		t.Fatalf("ollama requests = %d, want 1", len(ollamaHTTP.requests))
	}
	if len(ollamaHTTP.bodies) != 1 {
		t.Fatalf("captured request bodies = %d, want 1", len(ollamaHTTP.bodies))
	}
	if strings.Contains(ollamaHTTP.bodies[0], `"tools"`) {
		t.Fatalf("no-escalate tool-incompatible request still included tools: %s", ollamaHTTP.bodies[0])
	}
}

func TestService_Complete_NoEscalateRetriesSameTargetWithoutToolsAfterProviderRejection(t *testing.T) {
	ollamaHTTP := &sequenceHTTP{
		statusCodes: []int{400, 200},
		bodies: []string{
			`{"error":{"message":"registry.ollama.ai/library/phi4-reasoning:14b does not support tools","type":"invalid_request_error"}}`,
			`{"id":"ok","model":"phi4-reasoning:14b","choices":[{"message":{"content":"measured without tools"},"finish_reason":"stop"}],"usage":{}}`,
		},
	}
	ollamaClient, _ := NewClientWithHTTP(&Provider{
		Name: "ollama", URL: "http://ollama", Format: FormatOpenAI,
	}, ollamaHTTP)
	svc, _ := NewService(ServiceConfig{
		Primary: "ollama/phi4-reasoning:14b",
	}, nil)
	svc.providers["ollama"] = ollamaClient

	resp, err := svc.Complete(context.Background(), &Request{
		Model:      "ollama/phi4-reasoning:14b",
		Messages:   []Message{{Role: "user", Content: "test"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "list_tools"}}},
		NoEscalate: true,
	})
	if err != nil {
		t.Fatalf("Complete() err = %v, want same-target retry success", err)
	}
	if resp.Content != "measured without tools" {
		t.Fatalf("response = %q, want same-target retry response", resp.Content)
	}
	if len(ollamaHTTP.requests) != 2 {
		t.Fatalf("ollama requests = %d, want initial request plus same-target retry", len(ollamaHTTP.requests))
	}
	if len(ollamaHTTP.requestBody) != 2 {
		t.Fatalf("captured request bodies = %d, want 2", len(ollamaHTTP.requestBody))
	}
	if !strings.Contains(ollamaHTTP.requestBody[0], `"tools"`) {
		t.Fatalf("initial measured request did not include tools: %s", ollamaHTTP.requestBody[0])
	}
	if strings.Contains(ollamaHTTP.requestBody[1], `"tools"`) {
		t.Fatalf("same-target retry still included tools: %s", ollamaHTTP.requestBody[1])
	}
}

func TestModelSupportsTools_UsesConfiguredPolicyOnly(t *testing.T) {
	model := "ollama/phi4-reasoning:14b"
	if !modelSupportsTools(model, nil, nil) {
		t.Fatalf("unknown model was treated as tool-incompatible without configured policy")
	}
	if modelSupportsTools(model, nil, []string{"phi4-reasoning"}) {
		t.Fatalf("configured blocklist did not mark model as tool-incompatible")
	}
	if !modelSupportsTools(model, []string{"phi4-reasoning"}, []string{"phi4-reasoning"}) {
		t.Fatalf("configured allowlist should override configured blocklist")
	}
}

func TestService_Complete_RoutedOpenRouterNamespacePreservesOuterProvider(t *testing.T) {
	openRouterHTTP := &recordingHTTP{
		statusCode: 200,
		body:       `{"id":"or","model":"openai/gpt-4o-mini","choices":[{"message":{"content":"openrouter response"},"finish_reason":"stop"}],"usage":{}}`,
	}
	openAIHTTP := &recordingHTTP{
		statusCode: 401,
		body:       `{"error":{"message":"missing key"}}`,
	}

	openRouterClient, _ := NewClientWithHTTP(&Provider{
		Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI,
	}, openRouterHTTP)
	openAIClient, _ := NewClientWithHTTP(&Provider{
		Name: "openai", URL: "http://openai", Format: FormatOpenAI,
	}, openAIHTTP)

	svc, _ := NewService(ServiceConfig{
		Primary: "openrouter/openai/gpt-4o-mini",
		Providers: []Provider{
			{Name: "openrouter", URL: "http://openrouter", Format: FormatOpenAI},
			{Name: "openai", URL: "http://openai", Format: FormatOpenAI},
		},
	}, nil)
	svc.providers["openrouter"] = openRouterClient
	svc.providers["openai"] = openAIClient

	resp, err := svc.Complete(context.Background(), &Request{
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Content != "openrouter response" {
		t.Fatalf("resp.Content = %q, want openrouter response", resp.Content)
	}
	if len(openRouterHTTP.requests) != 1 {
		t.Fatalf("openrouter requests = %d, want 1", len(openRouterHTTP.requests))
	}
	if len(openAIHTTP.requests) != 0 {
		t.Fatalf("openai requests = %d, want 0", len(openAIHTTP.requests))
	}
}

func TestService_Complete_AllProvidersFail(t *testing.T) {
	failMock := &mockHTTP{statusCode: 500, body: "error"}
	client, _ := NewClientWithHTTP(&Provider{
		Name: "only", URL: "http://fail", Format: FormatOpenAI,
	}, failMock)

	svc, _ := NewService(ServiceConfig{Primary: "only"}, nil)
	svc.providers["only"] = client

	_, err := svc.Complete(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "test"}},
	})
	if err == nil {
		t.Error("should fail when all providers fail")
	}
}
