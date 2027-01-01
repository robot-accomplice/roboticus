// Code organization: part of package configcmd, split from setup.go by responsibility (the
// generated roboticus.toml text) to honor the ~500-line cap.
package configcmd

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// localChatHostTOML returns the [models.local_chat_host] block that turns on the
// bundled local chat host and pins the hardware-selected model, or an empty string
// when declined. The full GGUF spec is written so the choice is explicit, recorded,
// and reproducible; the model auto-provisions (SHA-verified) on first serve. A
// config-pinned spec takes precedence over the package floor default.
func localChatHostTOML(spec *llm.GGUFSpec) string {
	if spec == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n[models.local_chat_host]\nenable = true\n")
	sb.WriteString("\n[models.local_chat_host.gguf]\n")
	fmt.Fprintf(&sb, "repo = %q\n", spec.Repo)
	fmt.Fprintf(&sb, "revision = %q\n", spec.Revision)
	fmt.Fprintf(&sb, "file = %q\n", spec.File)
	fmt.Fprintf(&sb, "sha256 = %q\n", spec.SHA256)
	fmt.Fprintf(&sb, "size = %d\n", spec.Size)
	return sb.String()
}

func buildConfigTOML(name, provider, apiKey string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[agent]\nname = %q\n\n", name)
	sb.WriteString("[models]\n")

	switch provider {
	case "bundled":
		// Local-first bundled llama.cpp chat sidecar: a synthetic loopback provider
		// (no [providers.*] block, no API key). The router routes the primary to the
		// bundled chat host, which serves the local_chat_host GGUF configured below.
		// Name the real bundled floor model, never the an opaque placeholder (#2):
		// IsBundledChatRoute keys on the provider prefix so routing is identical, and a
		// fresh install's primary reads as the actual model. syncBundledChatPrimary keeps
		// it in sync if the operator later pins a different local model.
		fmt.Fprintf(&sb, "primary = %q\n\n", llm.SidecarChatRoutingSpecForSpec(llm.BundledChatGGUF))
	case "openai":
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("openai"))
		sb.WriteString("[providers.openai]\n")
		sb.WriteString("url = \"https://api.openai.com\"\n")
		sb.WriteString("tier = \"flagship\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("api_key_ref = \"openai_api_key\"\n")
	case "anthropic":
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("anthropic"))
		sb.WriteString("[providers.anthropic]\n")
		sb.WriteString("url = \"https://api.anthropic.com\"\n")
		sb.WriteString("tier = \"flagship\"\n")
		sb.WriteString("format = \"anthropic\"\n")
		sb.WriteString("api_key_ref = \"anthropic_api_key\"\n")
	case "google":
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("google"))
		sb.WriteString("[providers.google]\n")
		sb.WriteString("url = \"https://generativelanguage.googleapis.com\"\n")
		sb.WriteString("tier = \"T3\"\n")
		sb.WriteString("format = \"google\"\n")
		sb.WriteString("auth_header = \"x-goog-api-key\"\n")
		sb.WriteString("api_key_ref = \"google_api_key\"\n")
	case "moonshot":
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("moonshot"))
		sb.WriteString("[providers.moonshot]\n")
		sb.WriteString("url = \"https://api.moonshot.ai\"\n")
		sb.WriteString("tier = \"T2\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/v1/chat/completions\"\n")
		sb.WriteString("api_key_ref = \"moonshot_api_key\"\n")
	case "openrouter":
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("openrouter"))
		sb.WriteString("[providers.openrouter]\n")
		sb.WriteString("url = \"https://openrouter.ai/api\"\n")
		sb.WriteString("tier = \"T2\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/v1/chat/completions\"\n")
		sb.WriteString("auth_header = \"Authorization\"\n")
		sb.WriteString("api_key_ref = \"openrouter_api_key\"\n")
	case "deepseek":
		sb.WriteString("# Provider/model drift belongs in providers.toml; pin the model you intend to route here.\n")
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("deepseek"))
		sb.WriteString("[providers.deepseek]\n")
		sb.WriteString("url = \"https://api.deepseek.com\"\n")
		sb.WriteString("tier = \"T3\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/chat/completions\"\n")
		sb.WriteString("api_key_ref = \"deepseek_api_key\"\n")
		sb.WriteString("\n[providers.deepseek.behavior]\n")
		sb.WriteString("require_reasoning_content_for_tool_calls = true\n")
		sb.WriteString("reject_required_tool_choice = true\n")
	case "venice":
		sb.WriteString("# Provider/model drift belongs in providers.toml; pin the Venice model you intend to route here.\n")
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("venice"))
		sb.WriteString("[providers.venice]\n")
		sb.WriteString("url = \"https://api.venice.ai/api/v1\"\n")
		sb.WriteString("tier = \"T3\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/chat/completions\"\n")
		sb.WriteString("api_key_ref = \"venice_api_key\"\n")
	default:
		fmt.Fprintf(&sb, "primary = %q\n\n", core.DefaultModelForProvider("ollama"))
		sb.WriteString("[providers.ollama]\n")
		sb.WriteString("url = \"http://localhost:11434\"\n")
		sb.WriteString("tier = \"local\"\n")
		sb.WriteString("format = \"ollama\"\n")
		sb.WriteString("is_local = true\n")
	}

	if apiKey != "" {
		fmt.Fprintf(&sb, "\n# API key provided during setup; it is stored in keystore entry %s_api_key.\n", provider)
	}

	return sb.String()
}
