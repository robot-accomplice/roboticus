package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// sidecarPropsPath is llama-server's runtime-properties endpoint. With --jinja
// active it reports the chat template that was actually applied to the loaded
// GGUF, which is exactly the fact we must verify before trusting the route.
const sidecarPropsPath = "/props"

// sidecarProps is the subset of llama-server's /props payload we read: the chat
// template that --jinja resolved for the loaded model. An empty value means
// llama-server found NO usable template (the GGUF shipped without one and no
// override was supplied), so it fell back to built-in detection — the malformed-
// prompt -> garbage -> silent-canned-giveup root this gate exists to prevent.
type sidecarProps struct {
	ChatTemplate string `json:"chat_template"`
}

// ValidateSidecarChatTemplate is the fail-closed gate proving the bundled chat
// model has a USABLE chat template before the route is trusted.
//
// WHY this gate exists (the failure it prevents): the chat sidecar launches
// llama-server with --jinja so each GGUF's embedded chat template is applied
// (Qwen ChatML / Llama / Ministral [INST] / Gemma <start_of_turn> / ...). If a
// GGUF ships WITHOUT a usable template, --jinja cannot find one and llama.cpp
// silently falls back to its limited built-in detection, which mis-handles the
// prompt, produces garbage, and surfaces to the user as a canned giveup — a
// SILENT degrade. This gate detects that case from llama-server's own /props
// (the template it actually applied) and FAILS LOUD instead of serving garbage.
//
// Best-effort it is NOT: a transport error, a non-200, an unparseable body, or
// an empty chat_template all return a non-nil error so the caller can route the
// loud-fail through the supervisor's never-silent-degrade path. A normal model
// (e.g. the Qwen2.5 default, which carries a ChatML template) returns nil.
func ValidateSidecarChatTemplate(ctx context.Context, port int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, SidecarBaseURL(port)+sidecarPropsPath, nil)
	if err != nil {
		return fmt.Errorf("build chat-template probe request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("chat-template probe request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chat-template probe got HTTP %d from %s", resp.StatusCode, sidecarPropsPath)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read chat-template probe body: %w", err)
	}
	var props sidecarProps
	if err := json.Unmarshal(body, &props); err != nil {
		return fmt.Errorf("decode chat-template probe body: %w", err)
	}
	if strings.TrimSpace(props.ChatTemplate) == "" {
		return fmt.Errorf("model has no usable chat template; refusing to serve garbage (--jinja found none and built-in detection would produce malformed prompts -> canned giveups)")
	}
	return nil
}

// sidecarApplyTemplatePath renders messages through the loaded model's chat template without
// generating. A template that cannot render the given role sequence answers HTTP 400.
const sidecarApplyTemplatePath = "/apply-template"

// ProbeSidecarAcceptsTrailingSystem asks the running sidecar whether its chat template accepts the
// shape the context builder emits: a system message AFTER the user turn (system, user, system).
//
// It decides whether consolidateSystemMessages must run for this provider. Consolidation exists
// for strict templates (Mistral/Ministral raise "Only user and assistant roles are supported",
// e6ce8b89), but on a template that accepts the order it moves the trailing overlay in front of the
// user turn, and on 2026-10-01 that cost the bundled 3B its literal output contracts (7/10 in the
// original order, 0/10 consolidated; v1.7.0 RCA section 8).
//
// A rendered prompt is a definite yes and an HTTP 400 is a definite no. Anything else (no such
// endpoint on an older llama-server, a transport failure, another status) proves nothing about the
// template, so it is an error, and the caller keeps consolidating.
func ProbeSidecarAcceptsTrailingSystem(ctx context.Context, port int) (bool, error) {
	payload := []byte(`{"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"},{"role":"system","content":"s"}]}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, SidecarBaseURL(port)+sidecarApplyTemplatePath, strings.NewReader(string(payload)))
	if err != nil {
		return false, fmt.Errorf("build apply-template probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("apply-template probe request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	switch resp.StatusCode {
	case http.StatusOK:
		var out struct {
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.Prompt) == "" {
			return false, fmt.Errorf("apply-template probe returned 200 without a rendered prompt")
		}
		return true, nil
	case http.StatusBadRequest:
		return false, nil
	default:
		return false, fmt.Errorf("apply-template probe got HTTP %d from %s", resp.StatusCode, sidecarApplyTemplatePath)
	}
}
