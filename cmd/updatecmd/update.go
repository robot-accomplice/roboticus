package updatecmd

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/productknowledge"
)

var (
	updateCheckURL            = "https://api.github.com/repos/robot-accomplice/roboticus/releases/latest"
	updateReleaseTagURLFormat = "https://api.github.com/repos/robot-accomplice/roboticus/releases/tags/%s"
	UpdateHTTPClient          = &http.Client{Timeout: 30 * time.Second}
	// UpdateDownloadHTTPClient is for large asset/pack/binary downloads (tens of MB).
	// The 30s total timeout above is right for small JSON metadata but would abort a
	// legitimate in-progress download on a slow link mid-body (the v1.3.0 "context
	// deadline exceeded while reading body" upgrade failures). Downloads also retry.
	UpdateDownloadHTTPClient   = &http.Client{Timeout: 15 * time.Minute}
	updateReleasesURL          = "https://github.com/robot-accomplice/roboticus/releases"
	UpdateRegistryURL          = "https://kopos.ai/registry/manifest.json"
	updateBinaryFunc           = performUpdate
	updateMaintenance          = runUpdateMaintenance
	updateDownloadRetryDelays  = []time.Duration{1 * time.Second, 3 * time.Second}
	updateDownloadRetryWarning = func(format string, args ...any) {
		fmt.Printf(format, args...)
	}
)

type LatestRelease struct {
	TagName    string         `json:"tag_name"`
	HTMLURL    string         `json:"html_url"`
	Assets     []ReleaseAsset `json:"assets"`
	AssetsURL  string         `json:"assets_url"`
	TarballURL string         `json:"tarball_url"`
}

type ReleaseAsset struct {
	Name               string `json:"name"`
	APIURL             string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type RegistryManifest struct {
	Version string        `json:"version"`
	Packs   RegistryPacks `json:"packs"`
}

type RegistryPacks struct {
	Providers        ProviderPack          `json:"providers"`
	Skills           SkillPack             `json:"skills"`
	ProductKnowledge *ProductKnowledgePack `json:"product_knowledge,omitempty"`
	Plugins          *PluginCatalog        `json:"plugins,omitempty"`
}

type ProviderPack struct {
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
}

type SkillPack struct {
	SHA256 string            `json:"sha256"`
	Path   string            `json:"path"`
	Files  map[string]string `json:"files"`
}

type ProductKnowledgePack struct {
	SHA256 string `json:"sha256"`
	Path   string `json:"path"`
}

type PluginCatalog struct {
	Catalog []PluginCatalogEntry `json:"catalog"`
}

type PluginCatalogEntry struct {
	Name        string  `json:"name"`
	Version     string  `json:"version"`
	Description string  `json:"description"`
	Author      string  `json:"author"`
	SHA256      string  `json:"sha256"`
	Path        string  `json:"path"`
	MinVersion  *string `json:"min_version,omitempty"`
	Tier        string  `json:"tier"`
}

type updateState struct {
	BinaryVersion    string           `json:"binary_version"`
	LastCheck        string           `json:"last_check"`
	RegistryURL      string           `json:"registry_url"`
	InstalledContent installedContent `json:"installed_content"`
}

type installedContent struct {
	Providers        *contentRecord `json:"providers,omitempty"`
	Skills           *skillsRecord  `json:"skills,omitempty"`
	ProductKnowledge *contentRecord `json:"product_knowledge,omitempty"`
	VoiceRuntime     *contentRecord `json:"voice_runtime,omitempty"`
	EmbedderRuntime  *contentRecord `json:"embedder_runtime,omitempty"`
	WhisperRuntime   *contentRecord `json:"whisper_runtime,omitempty"`
	SpeechRuntime    *contentRecord `json:"speech_runtime,omitempty"`
}

type contentRecord struct {
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	InstalledAt string `json:"installed_at"`
}

type skillsRecord struct {
	Version     string            `json:"version"`
	Files       map[string]string `json:"files"`
	InstalledAt string            `json:"installed_at"`
}

type rawUpdateConfig struct {
	Update struct {
		RegistryURL string `toml:"registry_url"`
	} `toml:"update"`
	ProvidersFile string `toml:"providers_file"`
	Skills        struct {
		Directory string `toml:"directory"`
	} `toml:"skills"`
}

const (
	voiceRuntimePiperName       = "piper"
	voiceRuntimePiperModelName  = "en_US-lessac-low.onnx"
	voiceRuntimePiperConfigName = voiceRuntimePiperModelName + ".json"

	// embedderRuntimeSubdir is the install root for the bundled embedder sidecar
	// (under ConfigDir), and embedderRuntimeServerName the llama-server binary it
	// must contain — both matching internal/llm.SidecarBinaryPath.
	embedderRuntimeSubdir     = "embedder"
	embedderRuntimeServerName = "llama-server"

	// whisperRuntimeSubdir is the install root for the bundled whisper.cpp speech-to-text
	// sidecar (under ConfigDir), matching core.WhisperSidecarDirName; the binary it must
	// contain is core.WhisperServerBinaryName, which is what the daemon launches.
	whisperRuntimeSubdir = core.WhisperSidecarDirName

	// speechRuntimeSubdir is the install root for the macOS on-device Speech helper (under
	// ConfigDir), matching core.SpeechHelperDirName; the binary it must contain is
	// core.SpeechHelperBinaryName, which internal/voice resolves at transcription time.
	speechRuntimeSubdir     = core.SpeechHelperDirName
	speechRuntimeServerName = core.SpeechHelperBinaryName
)

func ResolveRegistryURL(configPath string) string {
	if val := strings.TrimSpace(os.Getenv("ROBOTICUS_REGISTRY_URL")); val != "" {
		return val
	}
	raw, err := loadRawUpdateConfig(configPath)
	if err == nil && strings.TrimSpace(raw.Update.RegistryURL) != "" {
		return strings.TrimSpace(raw.Update.RegistryURL)
	}
	return UpdateRegistryURL
}

func providersLocalPath(configPath string) string {
	raw, err := loadRawUpdateConfig(configPath)
	if err == nil && strings.TrimSpace(raw.ProvidersFile) != "" {
		return strings.TrimSpace(raw.ProvidersFile)
	}
	return filepath.Join(koposHome(), "providers.toml")
}

func skillsLocalDir(configPath string) string {
	raw, err := loadRawUpdateConfig(configPath)
	if err == nil && strings.TrimSpace(raw.Skills.Directory) != "" {
		return strings.TrimSpace(raw.Skills.Directory)
	}
	return filepath.Join(koposHome(), "skills")
}

func productKnowledgeLocalRoot() string {
	return filepath.Join(koposHome(), "product-knowledge")
}

func runUpdateAllWithOptions(ctx context.Context, opts updateAllOptions) error {
	currentVersion := opts.CurrentVersion
	pinnedVersion := opts.PinnedVersion
	refreshConfig := opts.RefreshConfig

	cmdutil.PrintSection("Roboticus Upgrade")
	cmdutil.PrintStep("roboticus %s (%s/%s)", currentVersion, runtime.GOOS, runtime.GOARCH)

	rel, upToDate, err := resolveTargetRelease(ctx, currentVersion, pinnedVersion)
	if err != nil {
		logUpdateStep("resolve_release", "error", currentVersion, pinnedVersion, err.Error())
		return fmt.Errorf("failed to resolve target release: %w", err)
	}
	targetVersion := normalizeVersion(rel.TagName)
	logUpdateStep("resolve_release", "ok", currentVersion, targetVersion, "")

	configPath := cmdutil.EffectiveConfigPath()
	if opts.DryRun {
		printDryRunPlan(os.Stdout, opts, rel, upToDate, configPath)
		logUpdateStep("dry_run", "ok", currentVersion, targetVersion, "")
		return nil
	}

	registryURL := ResolveRegistryURL(configPath)
	preflight, err := RunInstallCleanup(ctx, configPath, currentVersion)
	if err != nil {
		return fmt.Errorf("failed to run pre-upgrade cleanup: %w", err)
	}
	printedRepairs := map[string]struct{}{}
	printRepairActions(os.Stdout, preflight.Actions, printedRepairs, true)
	binaryChanged := false
	if !upToDate || isDevBuild(currentVersion) {
		if err := runSafeBinarySwap(ctx, opts, rel, configPath, targetVersion); err != nil {
			return err
		}
		binaryChanged = true
	}

	// Load state to check for already-completed steps (resumability).
	prevState, _ := loadUpdateState()
	manifest, manifestErr := FetchRegistryManifest(ctx, registryURL)

	// The "already at version X" short-circuits below ONLY apply when the
	// caller didn't ask for a refresh. With --refresh-config the user has
	// explicitly opted in to re-pulling the registry-published file, so we
	// must run the underlying apply* function rather than skipping it on
	// the basis of a matching state-file version.
	providersChanged, skillsChanged, productKnowledgeChanged, err := applyContentPacks(ctx, registryURL, configPath, refreshConfig, manifestErr, prevState, manifest)
	if err != nil {
		return err
	}

	voiceRuntimeChanged, voiceRuntimeErr := applyVoiceRuntimeUpdate(ctx, rel)
	if voiceRuntimeErr != nil {
		cmdutil.PrintWarn("voice runtime provisioning FAILED (local TTS unavailable until re-provisioned): %v", voiceRuntimeErr)
		voiceRuntimeChanged = false
	}

	embedderRuntimeChanged, embedderRuntimeErr := applyEmbedderRuntimeUpdate(ctx, rel)
	if embedderRuntimeErr != nil {
		cmdutil.PrintWarn("embedder runtime provisioning FAILED (embeddings on n-gram fallback until re-provisioned): %v", embedderRuntimeErr)
		embedderRuntimeChanged = false
	}

	whisperRuntimeChanged, whisperRuntimeErr := applyWhisperRuntimeUpdate(ctx, rel)
	if whisperRuntimeErr != nil {
		cmdutil.PrintWarn("whisper runtime provisioning FAILED (the bundled speech-to-text sidecar cannot run until re-provisioned): %v", whisperRuntimeErr)
		whisperRuntimeChanged = false
	}

	speechRuntimeChanged, speechRuntimeErr := applySpeechRuntimeUpdate(ctx, rel)
	if speechRuntimeErr != nil {
		cmdutil.PrintWarn("macOS Speech helper provisioning FAILED (on-device speech-to-text unavailable until re-provisioned): %v", speechRuntimeErr)
		speechRuntimeChanged = false
	}

	state, err := loadUpdateState()
	if err != nil {
		return err
	}
	state.LastCheck = nowRFC3339()
	state.RegistryURL = registryURL
	if binaryChanged {
		state.BinaryVersion = normalizeVersion(rel.TagName)
	}
	if err := saveUpdateState(state); err != nil {
		return err
	}
	if err := updateMaintenance(configPath); err != nil {
		return fmt.Errorf("post-update maintenance failed: %w", err)
	}
	if postflight, err := RunInstallCleanup(ctx, configPath, normalizeVersion(rel.TagName)); err != nil {
		return fmt.Errorf("post-upgrade cleanup failed: %w", err)
	} else {
		printRepairActions(os.Stdout, postflight.Actions, printedRepairs, false)
	}

	if !binaryChanged && !providersChanged && !skillsChanged && !productKnowledgeChanged && !voiceRuntimeChanged && !embedderRuntimeChanged && !whisperRuntimeChanged && !speechRuntimeChanged {
		cmdutil.PrintOK("Already up to date")
	}
	// Fail loud: the binary and content packs are now persisted, but a runtime
	// (embedder/voice/whisper) that failed to provision must surface as a non-zero exit
	// rather than a swallowed warning, so a degraded agent is never reported as a
	// clean upgrade. State and cleanup above already ran, so this is loud without
	// being a half-upgrade abort.
	return runtimeRefreshError(voiceRuntimeErr, embedderRuntimeErr, whisperRuntimeErr, speechRuntimeErr)
}

// applyContentPacks runs the providers, skills, and product-knowledge pack
// updates, honoring the already-at-version short-circuits and the
// --refresh-config opt-in. Extracted from runUpdateAll (~120-line cap).
func applyContentPacks(ctx context.Context, registryURL, configPath string, refreshConfig bool, manifestErr error, prevState updateState, manifest RegistryManifest) (bool, bool, bool, error) {
	var providersChanged bool
	if !refreshConfig && manifestErr == nil && providerPackCurrent(prevState.InstalledContent.Providers, manifest.Packs.Providers) {
		cmdutil.PrintNote("Provider pack already current (content %s)", shortHash(manifest.Packs.Providers.SHA256))
		providersChanged = false
	} else {
		var pErr error
		providersChanged, pErr = applyProvidersUpdate(ctx, registryURL, configPath, refreshConfig)
		if pErr != nil {
			if refreshConfig {
				return false, false, false, fmt.Errorf("provider update failed: %w", pErr)
			}
			cmdutil.PrintWarn("provider pack refresh skipped: %v", pErr)
			providersChanged = false
		}
	}

	var skillsChanged bool
	if !refreshConfig && manifestErr == nil && skillsPackCurrent(prevState.InstalledContent.Skills, manifest.Packs.Skills) {
		cmdutil.PrintNote("Skills pack already current")
		skillsChanged = false
	} else {
		var sErr error
		skillsChanged, sErr = applySkillsUpdate(ctx, registryURL, configPath, refreshConfig)
		if sErr != nil {
			if refreshConfig {
				return false, false, false, fmt.Errorf("skills update failed: %w", sErr)
			}
			cmdutil.PrintWarn("skills refresh skipped: %v", sErr)
			skillsChanged = false
		}
	}

	var productKnowledgeChanged bool
	if !refreshConfig && manifestErr == nil && productKnowledgePackCurrent(prevState.InstalledContent.ProductKnowledge, manifest.Packs.ProductKnowledge) {
		if _, err := os.Stat(filepath.Join(productKnowledgeLocalRoot(), productknowledge.ManifestRelativePath)); err == nil {
			cmdutil.PrintNote("Product knowledge pack already current (content %s)", shortHash(manifest.Packs.ProductKnowledge.SHA256))
			productKnowledgeChanged = false
		} else {
			var pkErr error
			productKnowledgeChanged, pkErr = applyProductKnowledgeUpdate(ctx, registryURL, refreshConfig)
			if pkErr != nil {
				if refreshConfig {
					return false, false, false, fmt.Errorf("product knowledge update failed: %w", pkErr)
				}
				cmdutil.PrintWarn("product knowledge refresh skipped: %v", pkErr)
				productKnowledgeChanged = false
			}
		}
	} else {
		var pkErr error
		productKnowledgeChanged, pkErr = applyProductKnowledgeUpdate(ctx, registryURL, refreshConfig)
		if pkErr != nil {
			if refreshConfig {
				return false, false, false, fmt.Errorf("product knowledge update failed: %w", pkErr)
			}
			cmdutil.PrintWarn("product knowledge refresh skipped: %v", pkErr)
			productKnowledgeChanged = false
		}
	}
	return providersChanged, skillsChanged, productKnowledgeChanged, nil
}

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Check for updates or update the binary",
	RunE: func(cmd *cobra.Command, args []string) error {
		// Default behavior when no subcommand: check for updates.
		return updateCheckCmd.RunE(cmd, args)
	},
}

var updateCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check for available updates",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Printf("roboticus %s (%s/%s)\n", cmdutil.Version, runtime.GOOS, runtime.GOARCH)
		rel, upToDate, err := checkForUpdate(cmd.Context(), cmdutil.Version)
		if err != nil {
			return fmt.Errorf("failed to check for updates: %w", err)
		}
		fmt.Printf("latest release: %s\n", normalizeVersion(rel.TagName))
		if normalizeVersion(cmdutil.Version) == "dev" {
			fmt.Printf("current build is a dev build; compare manually at %s\n", rel.HTMLURL)
			return nil
		}
		if upToDate {
			fmt.Println("status: up to date")
			return nil
		}
		fmt.Printf("status: update available at %s\n", rel.HTMLURL)
		return nil
	},
}

var updateAllCmd = &cobra.Command{
	Use:   "all",
	Short: "Download and install the latest release",
	Long: `Download and install the latest binary release.

Provider config (providers.toml) and skills are treated as user-owned
data. By default they are PRESERVED across upgrades: only the binary
is updated, and only the binary's checksum is verified.

Pass --refresh-config to also overwrite providers.toml and skills/*.md
with the registry-published versions (this DOES verify their checksums
and WILL clobber any local edits to those files).

Pass --version to install a specific release (e.g. --version v1.1.2)
instead of the latest. An explicit version is installed even if it equals
or is older than the running build (reinstall or downgrade), matching the
install.sh --version flag.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		yes, _ := cmd.Flags().GetBool("yes")
		refreshConfig, _ := cmd.Flags().GetBool("refresh-config")
		pinnedVersion, _ := cmd.Flags().GetString("version")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		forceDrain, _ := cmd.Flags().GetBool("force-drain")
		return runUpdateAllWithOptions(cmd.Context(), updateAllOptions{
			CurrentVersion: cmdutil.Version,
			PinnedVersion:  pinnedVersion,
			Yes:            yes,
			RefreshConfig:  refreshConfig,
			DryRun:         dryRun,
			ForceDrain:     forceDrain,
		})
	},
}

var updateBinaryCmd = &cobra.Command{
	Use:   "binary",
	Short: "Download and install the latest binary (alias for 'update all')",
	RunE:  updateAllCmd.RunE,
}

var upgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Upgrade the roboticus runtime",
}

var upgradeAllCmd = &cobra.Command{
	Use:   "all",
	Short: "Upgrade to the latest release (alias for 'update all')",
	Long:  updateAllCmd.Long,
	RunE:  updateAllCmd.RunE,
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version information",
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Printf("roboticus %s\n", cmdutil.Version)
		fmt.Printf("go:        %s\n", runtime.Version())
		fmt.Printf("os/arch:   %s/%s\n", runtime.GOOS, runtime.GOARCH)
	},
}

func init() {
	for _, c := range []*cobra.Command{updateAllCmd, updateBinaryCmd, upgradeAllCmd} {
		c.Flags().Bool("yes", false, "Skip confirmation prompt")
		c.Flags().Bool("refresh-config", false,
			"Also overwrite providers.toml and skills/*.md with the registry-published versions (clobbers local edits)")
		c.Flags().String("version", "",
			"Install a specific release version (e.g. v1.1.2) instead of the latest; reinstalls or downgrades as needed")
		c.Flags().Bool("dry-run", false, "Print each planned update step without modifying files, database, or service")
		c.Flags().Bool("force-drain", false, "Proceed with binary swap even if turns are still in flight")
	}

	updateCmd.AddCommand(updateCheckCmd, updateAllCmd, updateBinaryCmd, updateRollbackCmd, updateProvidersCmd, updateSkillsCmd)
	upgradeCmd.AddCommand(upgradeAllCmd)
}
