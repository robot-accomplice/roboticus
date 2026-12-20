package configcmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "kopos/cmd/internal/cmdutil"
	"kopos/internal/core"
	"kopos/internal/hardware"
	"kopos/internal/llm"
)

var setupCmd = &cobra.Command{
	Use:     "setup",
	Aliases: []string{"onboard"},
	Short:   "Interactive onboarding wizard",
	Long:    `Walks you through initial configuration: agent name, LLM provider, and API key.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		scanner := bufio.NewScanner(os.Stdin)

		// 1. Agent name.
		fmt.Print("Agent name [Kopos]: ")
		agentName := "Kopos"
		if scanner.Scan() {
			if v := strings.TrimSpace(scanner.Text()); v != "" {
				agentName = v
			}
		}

		// 2. LLM provider. 'bundled' is the local-first default: the agent runs a
		// bundled llama.cpp chat sidecar (no API key, no separate install, no Ollama).
		fmt.Println("Primary LLM provider: 'bundled' runs a local llama.cpp model with no API key (recommended, no Ollama needed).")
		fmt.Print("Provider (bundled/ollama/openai/anthropic/google/moonshot/openrouter/deepseek/venice) [bundled]: ")
		provider := "bundled"
		if scanner.Scan() {
			if v := strings.TrimSpace(strings.ToLower(scanner.Text())); v != "" {
				switch v {
				case "bundled", "ollama", "openai", "anthropic", "google", "moonshot", "openrouter", "deepseek", "venice":
					provider = v
				default:
					return fmt.Errorf("unsupported provider %q; choose bundled, ollama, openai, anthropic, google, moonshot, openrouter, deepseek, or venice", v)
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
				fmt.Fprintf(os.Stderr, "warning: no API key provided; set %s in the keystore later\n", keyName)
			}
		}

		// 4. Assess the hardware, then offer the local chat bootstrap. The assessment
		// (RAM + cores + GPU backend + the hardware-recommended model) is shown so the
		// choice is informed; the floor stays the default (fast bootstrap) and the
		// running agent re-checks under live contention (recommend_local_model).
		assessment := hardware.Detect(cmd.Context(), &core.Config{})
		chatChoice := promptLocalChatModel(scanner, assessment)

		// 5. Approval gates (KOP-391): a spend limit and a risk level, off by default.
		approvalsTOML, err := promptApprovals(scanner)
		if err != nil {
			return err
		}

		// Write config.
		configDir := core.ConfigDir()
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			return fmt.Errorf("failed to create config dir: %w", err)
		}

		configPath := filepath.Join(configDir, "kopos.toml")
		content := buildConfigTOML(agentName, provider, apiKey) + localChatHostTOML(chatChoice) + approvalsTOML

		if err := confirmConfigReplacement(scanner, configPath, setupForce, cmdutil.StdinIsInteractive()); err != nil {
			return err
		}
		// The canonical writer, not os.WriteFile: this REPLACES a possibly hand-tuned config, so it
		// needs the backup, the atomic swap, 0600, and validation -- a wizard that writes an invalid
		// config exit-0 just bricks the next load. BackupExisting is what makes the overwrite
		// recoverable; confirmConfigReplacement above is what makes it intentional.
		if _, err := core.WriteConfigRawToPathWithOptions(configPath, []byte(content),
			core.ConfigPatchOptions{BackupExisting: true, AllowAuthoritySurface: true}); err != nil {
			return fmt.Errorf("failed to write config: %w", err)
		}
		if apiKey != "" {
			ks, err := core.OpenKeystoreMachine()
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored (failed to open keystore): %v\n", err)
			} else if err := ks.Set(provider+"_api_key", apiKey); err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored (failed to update keystore): %v\n", err)
			} else if err := ks.Save(); err != nil {
				fmt.Fprintf(os.Stderr, "warning: API key not stored (failed to save keystore): %v\n", err)
			}
		}

		fmt.Printf("\nConfiguration written to %s\n", configPath)
		fmt.Printf("Agent: %s | Provider: %s\n", agentName, provider)
		if chatChoice != nil {
			fmt.Printf("Local chat model: %s (downloads on first start)\n", chatChoice.File)
			fmt.Println("Once running, ask the agent to recommend a local model for your hardware and it can switch for you.")
		}
		finishSetup(cmd, scanner)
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

	// Speed-aware budget discount: a model that FITS RAM is only recommended when this
	// machine's inference backend can run it at interactive speed (a discrete GPU can; an
	// integrated/CPU backend can't run the larger tiers fast enough). Derived once, applied to
	// both the floor check and the recommendation below.
	throughputFrac := hardware.BackendThroughputFraction(a.GPU, a.GPUVendor)

	// Low-RAM (or throughput-limited) host: the floor is the only sensible pick, so don't
	// burden the user with preference questions that would change nothing — a simple yes/no.
	if llm.SelectChatModelContendedThroughput(a.TotalRAMBytes, llm.HostProfileShared, throughputFrac).ID == floor.ID {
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

	// The hardware can run more than the floor. Ask three jargon-free questions (no
	// quantization / context-window / tokens-per-sec) so the recommendation fits how the
	// machine will ACTUALLY be used — resource sharing (contention headroom) and the
	// quality-vs-speed preference — not just its idle RAM.
	profile := askResourceSharing(scanner)
	useCase := askUseCase(scanner)
	preferQuality := askQualityVsSpeed(scanner)
	rec := llm.SelectChatModelContendedWeightedThroughput(a.TotalRAMBytes, profile, modelPreferenceWeights(preferQuality), throughputFrac)
	explainModelChoice(rec, profile, useCase, preferQuality)

	recGGUF := rec.GGUF
	fmt.Println("\nInstall it now? (no Ollama, no API key, downloads on first start)")
	fmt.Printf("  [Y] %s  (recommended for your answers, ~%.1fGB)\n", rec.Label, modelSizeGB(rec))
	if rec.ID != floor.ID {
		fmt.Printf("  [f] %s  (smallest floor, ~%.1fGB, fastest + most portable)\n", floor.Label, modelSizeGB(floor))
	}
	fmt.Println("  [n] none")
	fmt.Print("Choose [Y/f/n]: ")
	if !scanner.Scan() {
		return &recGGUF
	}
	switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
	case "", "y", "yes":
		return &recGGUF
	case "f", "floor":
		return &floorGGUF
	default:
		return nil
	}
}

// askResourceSharing asks whether the machine is shared with the user's own apps (needs
// headroom so a burst of apps doesn't push the model into swap) or mostly dedicated. SHARED
// is the safe default — the framework can't detect intent, so it asks (and can't detect
// headless-vs-desktop GUI either, so it must ask rather than assume).
func askResourceSharing(scanner *bufio.Scanner) llm.HostUsageProfile {
	fmt.Println("\nA few quick questions so I pick a model that runs well on your machine:")
	fmt.Println("1. Will you use this computer for other things (browser, work apps) while the agent runs,")
	fmt.Print("   or is it mostly dedicated to the agent? [shared/dedicated] (shared): ")
	if scanner.Scan() {
		switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
		case "dedicated", "d":
			return llm.HostProfileDedicated
		}
	}
	return llm.HostProfileShared
}

// askUseCase records what the machine is mostly for. It shapes the plain-language explanation
// and expectation-setting; the local catalog is general-purpose, so it does not by itself
// swing the pick (the sharing + preference answers do).
func askUseCase(scanner *bufio.Scanner) string {
	fmt.Println("2. What will you mostly use it for?")
	fmt.Print("   quick chats / research / coding / autonomous tasks [chats]: ")
	if scanner.Scan() {
		if v := strings.ToLower(strings.TrimSpace(scanner.Text())); v != "" {
			return v
		}
	}
	return "chats"
}

// askQualityVsSpeed asks the quality-vs-speed preference in plain terms, with the honest
// caution inline (advise-not-parent: a user who picks the heavier model isn't surprised by the
// timeouts they effectively chose). Default FAST — the everyday-assistant goal favors responsiveness.
func askQualityVsSpeed(scanner *bufio.Scanner) bool {
	fmt.Println("3. Prefer the smartest answers (slower, may occasionally time out on this machine),")
	fmt.Print("   or the fastest answers? [smart/fast] (fast): ")
	if scanner.Scan() {
		switch strings.ToLower(strings.TrimSpace(scanner.Text())) {
		case "smart", "smartest", "quality", "s":
			return true
		}
	}
	return false
}

// modelPreferenceWeights maps the quality-vs-speed answer to routing weights the weighted
// selector honors: quality leans toward the largest fitting tier, speed toward a smaller,
// faster one. Moderate (not extreme) so "fast" still lands on a capable model, not the floor.
func modelPreferenceWeights(preferQuality bool) llm.RoutingWeights {
	if preferQuality {
		return llm.RoutingWeights{Efficacy: 0.7, Speed: 0.3}
	}
	return llm.RoutingWeights{Efficacy: 0.3, Speed: 0.7}
}

// explainModelChoice states, in plain language, WHY this model was recommended from the user's
// answers, and — when they chose the smarter/heavier path — the honest timeout caution.
func explainModelChoice(rec llm.ChatModel, profile llm.HostUsageProfile, useCase string, preferQuality bool) {
	share := "sharing this machine with other apps"
	if profile == llm.HostProfileDedicated {
		share = "a mostly-dedicated machine"
	}
	pref := "fast answers"
	if preferQuality {
		pref = "the smartest answers"
	}
	fmt.Printf("\nFor %s and a preference for %s, I recommend %s (~%.1fGB).\n", share, pref, rec.Label, modelSizeGB(rec))
	if preferQuality {
		fmt.Println("Heads up: smarter models are heavier and slower; on this machine they may occasionally")
		fmt.Println("time out on long turns. You can switch to a faster model anytime in settings.")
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

var setupPersonalityCheck bool

// setupPersonalityCmd is the 5-question quick personality setup, or `--check` validation (KOP-390).
// Matches Rust's run_quick_personality_setup().
var setupPersonalityCmd = &cobra.Command{
	Use:   "personality",
	Short: "Quick 5-question personality setup (generates OS.toml + FIRMWARE.toml) or validate with --check",
	RunE: func(cmd *cobra.Command, args []string) error {
		if setupPersonalityCheck {
			return runCheckPersonalityFiles(cmd)
		}
		scanner := bufio.NewScanner(os.Stdin)

		cfgVal := core.DefaultConfig()
		workspaceDir := cfgVal.Agent.Workspace
		if workspaceDir == "" {
			workspaceDir = filepath.Join(core.ConfigDir(), "workspace")
		}

		// Q1: Agent name.
		fmt.Print("  Agent name [Kopos]: ")
		agentName := "Kopos"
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
		fmt.Println("\n  Run 'kopos serve' to start with this personality.")
		return nil
	},
}

func runCheckPersonalityFiles(cmd *cobra.Command) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		cfg = core.DefaultConfig()
	}
	workspaceDir := cfg.Agent.Workspace
	if workspaceDir == "" {
		workspaceDir = filepath.Join(core.ConfigDir(), "workspace")
	}
	findings, err := core.CheckPersonalityFiles(
		workspaceDir,
		cfg.Personality.OSPath,
		cfg.Personality.FirmwarePath,
		cfg.Personality.OperatorPath,
		"DIRECTIVES.toml",
	)
	if err != nil {
		return err
	}
	if len(findings) == 0 {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Personality files in %s: OK (no unknown or misplaced keys)\n", workspaceDir)
		return nil
	}
	for _, f := range findings {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "unknown or misplaced key: %s\n", f.String())
	}
	return fmt.Errorf("found %d unknown or misplaced TOML key(s) in personality files", len(findings))
}

func init() {
	setupCmd.Flags().BoolVar(&setupForce, "force", false,
		"replace an existing config without prompting (a backup is saved first)")
	setupPersonalityCmd.Flags().BoolVar(&setupPersonalityCheck, "check", false,
		"validate OS.toml, FIRMWARE.toml, OPERATOR.toml, and DIRECTIVES.toml for unknown or misplaced keys")
	setupCmd.AddCommand(setupPersonalityCmd)
}

// setupForce skips the existing-config confirmation. Required for a non-interactive run.
var setupForce bool

// confirmConfigReplacement stops `setup` from silently destroying a configured install.
//
// setup builds a fresh minimal config and writes it wholesale, so re-running it on a configured
// machine -- to change one API key, or by simple mistake -- replaced a hand-tuned config with a
// handful of sections. There was no existence check, no prompt, and no backup: the config was
// simply gone. (The atomicWriteFile test guard does not help here; it only fires under `go test`.)
//
// First run stays frictionless: no file, no prompt. Otherwise the operator is told exactly what
// exists and decides. Non-interactive callers cannot be asked, so they are refused and pointed at
// --force rather than defaulted through, since a prompt reading EOF would silently proceed.
func confirmConfigReplacement(scanner *bufio.Scanner, path string, force, interactive bool) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil // first run: nothing to lose
	}
	if err != nil {
		return fmt.Errorf("check existing config %s: %w", path, err)
	}
	if force {
		fmt.Printf("Replacing existing config %s (%d bytes); a backup will be saved first.\n", path, info.Size())
		return nil
	}
	if !interactive {
		return fmt.Errorf("a config already exists at %s (%d bytes) and setup would replace it.\n"+
			"Re-run with --force to replace it (a backup is saved first), or use `kopos config set <key> <value>` to change individual settings",
			path, info.Size())
	}

	fmt.Printf("\nA config already exists at %s (%d bytes).\n", path, info.Size())
	fmt.Println("setup writes a fresh config, so your current settings would be REPLACED (a backup is saved first).")
	fmt.Println("To change individual settings instead, answer N and use: kopos config set <key> <value>")
	fmt.Print("Replace it? [y/N]: ")
	if !scanner.Scan() {
		return fmt.Errorf("setup cancelled: existing config %s left unchanged", path)
	}
	if ans := strings.TrimSpace(strings.ToLower(scanner.Text())); ans != "y" && ans != "yes" {
		return fmt.Errorf("setup cancelled: existing config %s left unchanged", path)
	}
	return nil
}
