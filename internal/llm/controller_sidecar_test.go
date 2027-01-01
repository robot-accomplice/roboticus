package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestControllerSidecarPort_DistinctFromAllOtherSidecars(t *testing.T) {
	ports := map[string]int{
		"DefaultSidecarPort":         DefaultSidecarPort,
		"DefaultChatSidecarPort":     DefaultChatSidecarPort,
		"DefaultWhisperSidecarPort":  DefaultWhisperSidecarPort,
		"DefaultWhisperUpstreamPort": DefaultWhisperUpstreamPort,
	}
	for name, port := range ports {
		if DefaultControllerSidecarPort == port {
			t.Fatalf("DefaultControllerSidecarPort (%d) collides with %s (%d)", DefaultControllerSidecarPort, name, port)
		}
	}
}

func TestEffectiveControllerHost_DisabledByDefaultAndNeverInChatProviders(t *testing.T) {
	cfg := core.DefaultConfig()
	if _, enabled := EffectiveControllerHost(&cfg); enabled {
		t.Fatal("controller sidecar must be disabled by default")
	}

	// Enabled without GGUF stays disabled (fail-quiet).
	cfg.Models.Controller.Enable = true
	if _, enabled := EffectiveControllerHost(&cfg); enabled {
		t.Fatal("controller sidecar with Enable=true and empty GGUF must stay disabled")
	}

	// Enabled with pinned GGUF activates, and ProvidersFromConfig must NOT register it as a chat route.
	cfg.Models.Controller.GGUF = core.GGUFSpecConfig{
		Repo:     "org/controller-0.3b",
		Revision: "deadbeef",
		File:     "controller.gguf",
		SHA256:   strings.Repeat("a", 64),
		Size:     300_000_000,
	}
	spec, enabled := EffectiveControllerHost(&cfg)
	if !enabled || spec.File != "controller.gguf" {
		t.Fatalf("EffectiveControllerHost = (%+v, %v), want enabled controller.gguf", spec, enabled)
	}
	providers, _ := ProvidersFromConfig(&cfg)
	for _, p := range providers {
		if p.Name == controllerSidecarClientName || strings.Contains(p.URL, "11439") {
			t.Fatalf("controller sidecar must never be registered as a chat routing provider: %+v", p)
		}
	}
}

func TestControllerClient_TargetsConfiguredPort(t *testing.T) {
	t.Setenv(EnvControllerSidecarPort, "19439")
	c, err := ControllerClient(0)
	if err != nil {
		t.Fatalf("ControllerClient: %v", err)
	}
	if c == nil || c.provider == nil || c.provider.URL != "http://127.0.0.1:19439" {
		t.Fatalf("ControllerClient URL = %+v, want http://127.0.0.1:19439", c)
	}
}

type stubControllerCompleter struct {
	content string
	err     error
}

func (s *stubControllerCompleter) Complete(_ context.Context, _ *Request) (*Response, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &Response{Content: s.content}, nil
}

func TestEvaluateShadowEscalation_RecordsAgreementDivergenceAndErrors(t *testing.T) {
	agree := EvaluateShadowEscalation(context.Background(), &stubControllerCompleter{
		content: `{"escalate": true, "reason": "multi-file refactor"}`,
	}, "controller.gguf", ShadowEscalationInput{
		TurnText:              "Refactor the entire auth subsystem.",
		PrimaryRoute:          "bundled-llama.cpp/small",
		DeterministicEscalate: true,
		DeterministicReason:   "complex_task",
	})
	if agree.Err != nil || !agree.ControllerEscalate || !agree.Agreed {
		t.Fatalf("expected agreement, got %+v", agree)
	}

	diverge := EvaluateShadowEscalation(context.Background(), &stubControllerCompleter{
		content: `{"escalate": false, "reason": "simple lookup"}`,
	}, "controller.gguf", ShadowEscalationInput{
		TurnText:              "What time is it?",
		PrimaryRoute:          "bundled-llama.cpp/small",
		DeterministicEscalate: true,
	})
	if diverge.Err != nil || diverge.ControllerEscalate || diverge.Agreed {
		t.Fatalf("expected divergence, got %+v", diverge)
	}

	failed := EvaluateShadowEscalation(context.Background(), &stubControllerCompleter{
		err: errors.New("connection refused"),
	}, "controller.gguf", ShadowEscalationInput{TurnText: "hi"})
	if failed.Err == nil {
		t.Fatal("expected error outcome when controller client fails")
	}
}

type channelControllerCompleter struct {
	called chan *Request
	reply  string
}

func (c *channelControllerCompleter) Complete(_ context.Context, req *Request) (*Response, error) {
	c.called <- req
	return &Response{Content: c.reply}, nil
}

func TestResolveRequestModel_FiresShadowEscalationWithoutMutatingRoute(t *testing.T) {
	svc, err := NewService(ServiceConfig{Primary: "bundled-llama.cpp/bundled-local"}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctrl := &channelControllerCompleter{
		called: make(chan *Request, 1),
		reply:  `{"escalate": true, "reason": "complex architecture question"}`,
	}
	svc.SetShadowController(ctrl, "controller-1b.gguf")

	req := &Request{
		Messages: []Message{{Role: "user", Content: "Design a distributed consensus protocol."}},
	}
	svc.resolveRequestModel(context.Background(), req)
	if req.Model != "bundled-llama.cpp/bundled-local" {
		t.Fatalf("req.Model = %q, want unchanged primary route", req.Model)
	}

	select {
	case got := <-ctrl.called:
		if got.Model != "controller-1b.gguf" {
			t.Errorf("shadow request model = %q, want controller-1b.gguf", got.Model)
		}
		if !got.NoEscalate || !got.NoReasoning {
			t.Errorf("shadow request must set NoEscalate and NoReasoning: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected shadow escalation call to fire asynchronously")
	}

	// NoEscalate requests must never trigger the shadow controller.
	noEscReq := &Request{
		NoEscalate: true,
		Messages:   []Message{{Role: "user", Content: "Internal background turn."}},
	}
	svc.resolveRequestModel(context.Background(), noEscReq)
	select {
	case unexpected := <-ctrl.called:
		t.Fatalf("unexpected shadow call for NoEscalate request: %+v", unexpected)
	case <-time.After(50 * time.Millisecond):
	}
}
