package configcmd

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

var setupCmd = &cobra.Command{
	Use:     "setup",
	Aliases: []string{"onboard"},
	Short:   "Interactive onboarding wizard",
	Long:    `Walks you through initial configuration: agent name, LLM provider, and API key.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		scanner := bufio.NewScanner(os.Stdin)

		// 1. Agent name.
		fmt.Print("Agent name [Roboticus]: ")
		agentName := "Roboticus"
		if scanner.Scan() {
			if v := strings.TrimSpace(scanner.Text()); v != "" {
				agentName = v
			}
		}

		// 2. LLM provider. 'bundled' is the local-first default: the agent runs a
		// bundled llama.cpp chat sidecar (no API key, no separate install, no Ollama).
		fmt.Println("Primary LLM provider — 'bundled' runs a local llama.cpp model with no API key (recommended, no Ollama needed).")
		fmt.Print("Provider (bundled/ollama/openai/anthropic/google/moonshot/openrouter/deepseek/venice) [bundled]: ")
		provider := "bundled"
		if scanner.Scan() {
			if v := strings.TrimSpace(strings.ToLower(scanner.Text())); v != "" {
				switch v {
				case "bundled", "ollama", "openai", "anthropic", "google", "moonshot", "openrouter", "deepseek", "venice":
					provider = v
				default:
					return fmt.Errorf("unsupported provider %q — choose bundled, ollama, openai, anthropic, google, moonshot, openrouter, deepseek, or venice", v)
				}
			}
		}

		// 3. API key (for cloud providers only; bundled and ollama are local).
		var apiKey string
		if provider != "ollama" && provider != "bundled" {
			keyName := provider + "_api_key"
			fmt.Printf("API key (will be stored in keystore entry %s): ", keyName)
			if scanner.Scan() {
				apiKey = strings.TrimSpace(scanner.Text())
			}
			if apiKey == "" {
				fmt.Fprintf(os.Stderr, "warning: no API key provided — set %s in the keystore later\n", keyName)
			}
		}

		// 4. Assess the hardware, then offer the local chat bootstrap. The assessment
		// (RAM + cores + GPU backend + the hardware-recommended model) is shown so the
		// choice is informed; the floor stays the default (fast bootstrap) and the
		// running agent re-checks under live contention (recommend_local_model).
		assessment := hardware.Detect(cmd.Context(), &core.Config{})
		chatChoice := promptLocalChatModel(scanner, assessment)

		// Write config.
		configDir := core.ConfigDir()
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			return fmt.Errorf("failed to create config dir: %w", err)
		}

		configPath := filepath.Join(configDir, "roboticus.toml")
		content := buildConfigTOML(agentName, provider, apiKey) + localChatHostTOML(chatChoice)

		if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
			return fmt.Errorf("failed to write config: %w", err)
		}
		if apiKey != "" {
			ks, err := core.OpenKeystoreMachine()
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored — failed to open keystore: %v\n", err)
			} else if err := ks.Set(provider+"_api_key", apiKey); err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored — failed to update keystore: %v\n", err)
			} else if err := ks.Save(); err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored — failed to save keystore: %v\n", err)
			}
		}

		fmt.Printf("\nConfiguration written to %s\n", configPath)
		fmt.Printf("Agent: %s | Provider: %s\n", agentName, provider)
		if chatChoice != nil {
			fmt.Printf("Local chat model: %s (downloads on first start)\n", chatChoice.File)
			fmt.Println("Once running, ask the agent to recommend a local model for your hardware and it can switch for you.")
		}
		fmt.Println("Run 'roboticus serve' to start.")
		return nil
	},
}

// promptLocalChatModel shows the hardware assessment, then offers to install a local
// chat bootstrap, returning the chosen model's spec (nil when declined). The FLOOR is
// the default (Enter/y), a fast bootstrap that runs on any machine; when the hardware
// supports a larger model the user can opt straight into the hardware-recommended one
// ('r'). Either way the running agent re-checks under live contention via
// recommend_local_model and can switch with set_local_model. No Ollama, no API key.
func promptLocalChatModel(scanner *bufio.Scanner, a hardware.Assessment) *llm.GGUFSpec {
	printHardwareAssessment(a)
	floor := llm.FloorChatModel()
	floorGGUF := floor.GGUF
	rec := a.RecommendedChatModel

	// Recommended == floor (a low-RAM host): one sensible bootstrap, so a simple yes/no.
	if rec.ID == floor.ID {
		fmt.Printf("\nInstall a local chat assistant to start with (%s, ~%.1fGB, runs on any machine)?\n", floor.Label, modelSizeGB(floor))
		fmt.Println("It needs no Ollama and no API key, and downloads on first start.")
		fmt.Print("Install local chat assistant [Y/n]: ")
		if !scanner.Scan() {
			return &floorGGUF
		}
		switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
		case "", "y", "yes":
			return &floorGGUF
		default:
			return nil
		}
	}

	// The hardware supports a larger model than the floor. Default stays the floor (fast
	// bootstrap; the agent can upgrade under live contention), with an opt-in to the
	// hardware-recommended model now.
	recGGUF := rec.GGUF
	fmt.Println("\nInstall a local chat assistant to start with? (no Ollama, no API key, downloads on first start)")
	fmt.Printf("  [Y] %s  (~%.1fGB floor, runs on any machine, fast)\n", floor.Label, modelSizeGB(floor))
	fmt.Printf("  [r] %s  (recommended for your hardware, ~%.1fGB)\n", rec.Label, modelSizeGB(rec))
	fmt.Println("  [n] none")
	fmt.Print("Choose [Y/r/n]: ")
	if !scanner.Scan() {
		return &floorGGUF
	}
	switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
	case "", "y", "yes":
		return &floorGGUF
	case "r", "rec", "recommended":
		return &recGGUF
	default:
		return nil
	}
}

// modelSizeGB renders a model's download size in GB for the prompts.
func modelSizeGB(m llm.ChatModel) float64 { return float64(m.GGUF.Size) / (1 << 30) }

// printHardwareAssessment shows the install-time hardware summary + the recommended
// model, so the user's bootstrap choice is informed by what the machine can run.
func printHardwareAssessment(a hardware.Assessment) {
	ramGB := float64(a.TotalRAMBytes) / (1 << 30)
	fmt.Printf("\nHardware assessment: %.1f GB RAM, %d physical cores, %s.\n", ramGB, a.PhysicalCores, gpuDescription(a.GPU))
	fmt.Printf("Recommended local chat model for this hardware: %s.\n", a.RecommendedChatModel.Label)
}

// gpuDescription renders the GPU backend honestly: Metal is confirmed on macOS; Vulkan
// is a platform capability used only IF a compatible GPU is present (confirmed at first
// run by the chat host's functional probe); otherwise CPU inference.
func gpuDescription(b hardware.GPUBackend) string {
	switch b {
	case hardware.GPUBackendMetal:
		return "Metal GPU acceleration"
	case hardware.GPUBackendVulkan:
		return "Vulkan GPU acceleration (if a compatible GPU is present)"
	default:
		return "CPU inference (no GPU offload)"
	}
}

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
		// Name the real bundled floor model, never the "bundled-local" placeholder (#2):
		// IsBundledChatRoute keys on the provider prefix so routing is identical, and a
		// fresh install's primary reads as the actual model. syncBundledChatPrimary keeps
		// it in sync if the operator later pins a different local model.
		fmt.Fprintf(&sb, "primary = %q\n\n", llm.SidecarChatRoutingSpecForSpec(llm.BundledChatGGUF))
	case "openai":
		sb.WriteString("primary = \"gpt-4o\"\n\n")
		sb.WriteString("[providers.openai]\n")
		sb.WriteString("url = \"https://api.openai.com\"\n")
		sb.WriteString("tier = \"flagship\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("api_key_ref = \"openai_api_key\"\n")
	case "anthropic":
		sb.WriteString("primary = \"claude-sonnet-4-20250514\"\n\n")
		sb.WriteString("[providers.anthropic]\n")
		sb.WriteString("url = \"https://api.anthropic.com\"\n")
		sb.WriteString("tier = \"flagship\"\n")
		sb.WriteString("format = \"anthropic\"\n")
		sb.WriteString("api_key_ref = \"anthropic_api_key\"\n")
	case "google":
		sb.WriteString("primary = \"google/gemini-3.1-pro-preview\"\n\n")
		sb.WriteString("[providers.google]\n")
		sb.WriteString("url = \"https://generativelanguage.googleapis.com\"\n")
		sb.WriteString("tier = \"T3\"\n")
		sb.WriteString("format = \"google\"\n")
		sb.WriteString("auth_header = \"x-goog-api-key\"\n")
		sb.WriteString("api_key_ref = \"google_api_key\"\n")
	case "moonshot":
		sb.WriteString("primary = \"moonshot/kimi-k2.5\"\n\n")
		sb.WriteString("[providers.moonshot]\n")
		sb.WriteString("url = \"https://api.moonshot.ai\"\n")
		sb.WriteString("tier = \"T2\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/v1/chat/completions\"\n")
		sb.WriteString("api_key_ref = \"moonshot_api_key\"\n")
	case "openrouter":
		sb.WriteString("primary = \"openrouter/google/gemini-3.1-pro-preview\"\n\n")
		sb.WriteString("[providers.openrouter]\n")
		sb.WriteString("url = \"https://openrouter.ai/api\"\n")
		sb.WriteString("tier = \"T2\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/v1/chat/completions\"\n")
		sb.WriteString("auth_header = \"Authorization\"\n")
		sb.WriteString("api_key_ref = \"openrouter_api_key\"\n")
	case "deepseek":
		sb.WriteString("# Provider/model drift belongs in providers.toml; pin the model you intend to route here.\n")
		sb.WriteString("primary = \"deepseek/deepseek-v4-flash\"\n\n")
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
		sb.WriteString("primary = \"venice/zai-org-glm-5.1\"\n\n")
		sb.WriteString("[providers.venice]\n")
		sb.WriteString("url = \"https://api.venice.ai/api/v1\"\n")
		sb.WriteString("tier = \"T3\"\n")
		sb.WriteString("format = \"openai\"\n")
		sb.WriteString("chat_path = \"/chat/completions\"\n")
		sb.WriteString("api_key_ref = \"venice_api_key\"\n")
	default:
		sb.WriteString("primary = \"llama3.2\"\n\n")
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

// setupPersonalityCmd is the 5-question quick personality setup.
// Matches Rust's run_quick_personality_setup().
var setupPersonalityCmd = &cobra.Command{
	Use:   "personality",
	Short: "Quick 5-question personality setup (generates OS.toml + FIRMWARE.toml)",
	RunE: func(cmd *cobra.Command, args []string) error {
		scanner := bufio.NewScanner(os.Stdin)

		cfgVal := core.DefaultConfig()
		workspaceDir := cfgVal.Agent.Workspace
		if workspaceDir == "" {
			workspaceDir = filepath.Join(core.ConfigDir(), "workspace")
		}

		// Q1: Agent name.
		fmt.Print("  Agent name [Roboticus]: ")
		agentName := "Roboticus"
		if scanner.Scan() {
			if v := strings.TrimSpace(scanner.Text()); v != "" {
				agentName = v
			}
		}

		// Q2: Formality.
		fmt.Print("  Communication style (formal/balanced/casual) [balanced]: ")
		formality := "balanced"
		if scanner.Scan() {
			if v := strings.TrimSpace(strings.ToLower(scanner.Text())); v != "" {
				switch v {
				case "formal", "balanced", "casual":
					formality = v
				default:
					fmt.Fprintf(os.Stderr, "  (using 'balanced')\n")
				}
			}
		}

		// Q3: Proactiveness.
		fmt.Print("  Proactiveness (wait/suggest/initiative) [suggest]: ")
		proactiveness := "suggest"
		if scanner.Scan() {
			if v := strings.TrimSpace(strings.ToLower(scanner.Text())); v != "" {
				switch v {
				case "wait", "suggest", "initiative":
					proactiveness = v
				default:
					fmt.Fprintf(os.Stderr, "  (using 'suggest')\n")
				}
			}
		}

		// Q4: Domain.
		fmt.Print("  Primary domain (general/developer/business/creative/research) [general]: ")
		domain := "general"
		if scanner.Scan() {
			if v := strings.TrimSpace(strings.ToLower(scanner.Text())); v != "" {
				switch v {
				case "general", "developer", "business", "creative", "research":
					domain = v
				default:
					fmt.Fprintf(os.Stderr, "  (using 'general')\n")
				}
			}
		}

		// Q5: Boundaries.
		fmt.Print("  Hard boundaries (topics/actions off-limits, or Enter to skip): ")
		var boundaries string
		if scanner.Scan() {
			boundaries = strings.TrimSpace(scanner.Text())
		}

		// Generate OS.toml.
		osContent := core.GenerateOsTOML(agentName, formality, proactiveness, domain)

		// Generate FIRMWARE.toml.
		fwContent := core.GenerateFirmwareTOML(boundaries)

		// Write to workspace.
		if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
			return fmt.Errorf("failed to create workspace dir: %w", err)
		}
		osPath := filepath.Join(workspaceDir, "OS.toml")
		if err := os.WriteFile(osPath, []byte(osContent), 0o644); err != nil {
			return fmt.Errorf("failed to write OS.toml: %w", err)
		}
		fwPath := filepath.Join(workspaceDir, "FIRMWARE.toml")
		if err := os.WriteFile(fwPath, []byte(fwContent), 0o644); err != nil {
			return fmt.Errorf("failed to write FIRMWARE.toml: %w", err)
		}

		fmt.Println()
		printConfigField("Personality", agentName)
		printConfigField("OS.toml", osPath)
		printConfigField("FIRMWARE.toml", fwPath)
		fmt.Println("\n  Run 'roboticus serve' to start with this personality.")
		return nil
	},
}

func init() {
	setupCmd.AddCommand(setupPersonalityCmd)
}
