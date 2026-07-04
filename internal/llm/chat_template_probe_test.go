package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// WHY these tests matter: the bundled chat sidecar launches llama-server with
// --jinja so each GGUF's embedded chat template applies. If a GGUF has NO usable
// template, --jinja silently falls back to built-in detection, which mis-handles
// the prompt and produces garbage that reaches the user as a canned giveup. That
// silent degrade is exactly what ValidateSidecarChatTemplate must catch and FAIL
// LOUD on. A test that only checked "probe returns nil for a good /props" could
// not fail when the no-template case regressed — so the central case here is the
// MISSING-template loud-fail.

// propsServer serves llama-server's /props with the given chat_template JSON
// fragment, mirroring the real endpoint the probe reads.
func propsServer(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sidecarPropsPath {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestValidateSidecarChatTemplate_MissingTemplateFailsLoud(t *testing.T) {
	// A GGUF without a usable template: --jinja resolved nothing, so /props reports
	// an empty chat_template. The probe MUST error so the caller routes a loud-fail
	// instead of serving garbage giveups.
	srv := propsServer(t, `{"chat_template":""}`, http.StatusOK)
	err := ValidateSidecarChatTemplate(context.Background(), serverPort(t, srv))
	if err == nil {
		t.Fatal("expected loud-fail for an empty chat_template; got nil (would serve garbage silently)")
	}
	if !strings.Contains(err.Error(), "no usable chat template") {
		t.Fatalf("error should name the no-usable-template cause; got %q", err.Error())
	}
}

func TestValidateSidecarChatTemplate_AbsentTemplateFieldFailsLoud(t *testing.T) {
	// The field absent entirely (older/odd builds) is the same hazard as empty:
	// no template was applied. Treat it as a loud-fail, not a silent pass.
	srv := propsServer(t, `{"model_path":"/x/qwen.gguf"}`, http.StatusOK)
	if err := ValidateSidecarChatTemplate(context.Background(), serverPort(t, srv)); err == nil {
		t.Fatal("expected loud-fail when chat_template is absent; got nil")
	}
}

func TestValidateSidecarChatTemplate_PresentTemplateServes(t *testing.T) {
	// The normal case (e.g. the Qwen2.5 default carries a ChatML template): /props
	// reports a non-empty chat_template, so the probe passes and the route serves.
	const chatML = "{% for message in messages %}<|im_start|>{{ message.role }}\n{{ message.content }}<|im_end|>\n{% endfor %}"
	body := `{"chat_template":` + jsonQuote(chatML) + `}`
	srv := propsServer(t, body, http.StatusOK)
	if err := ValidateSidecarChatTemplate(context.Background(), serverPort(t, srv)); err != nil {
		t.Fatalf("a model with a real chat template must serve; got error %v", err)
	}
}

func TestValidateSidecarChatTemplate_Non200FailsLoud(t *testing.T) {
	// /props unreachable-as-error (non-200) is not a "no template" signal but it is
	// still a refusal-to-trust: the gate must not pass when it cannot confirm the
	// template. Surface it loudly rather than degrade silently.
	srv := propsServer(t, "service unavailable", http.StatusServiceUnavailable)
	if err := ValidateSidecarChatTemplate(context.Background(), serverPort(t, srv)); err == nil {
		t.Fatal("expected error when /props returns non-200; got nil")
	}
}

// jsonQuote escapes s as a JSON string literal (including surrounding quotes) so
// the table template embeds cleanly in the /props body.
func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
