package updatecmd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

var keystoreCmd = &cobra.Command{
	Use:   "keystore",
	Short: "Manage the encrypted keystore",
}

var keystoreStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show keystore lock/unlock status",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		ks, err := core.OpenKeystoreMachineForConfig(&cfg)
		if err != nil {
			return err
		}
		rows, configured, total := providerKeystoreStatusRows(cfg, ks)

		if len(rows) > 0 {
			cmdutil.OutputTable([]string{"Provider", "Status", "Lookup"}, rows)
			printUpdateField("Configured providers", fmt.Sprintf("%d/%d", configured, total))
		}
		if configured > 0 {
			printUpdateField("Keystore status", "accessible (provider keys configured)")
		} else {
			printUpdateField("Keystore status", "no provider keys configured; use `roboticus keystore set <provider>` to add API keys")
		}

		return nil
	},
}

var keystoreVerifyProviderModel string
var keystoreVerifyProviderTimeout time.Duration

var keystoreVerifyProviderCmd = &cobra.Command{
	Use:   "verify-provider <PROVIDER>",
	Short: "Verify provider access through the runtime keystore resolver",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
		ks, err := core.OpenKeystoreMachineForConfig(&cfg)
		if err != nil {
			return err
		}
		result, err := verifyProviderAccess(cmd.Context(), cfg, ks, args[0], keystoreVerifyProviderModel, keystoreVerifyProviderTimeout)
		if err != nil {
			return err
		}
		printUpdateField("Provider", result.Provider)
		printUpdateField("Model", result.Model)
		printUpdateField("Verification", result.Status)
		return nil
	},
}

type providerVerificationResult struct {
	Provider string
	Model    string
	Status   string
}

func verifyProviderAccess(ctx context.Context, cfg core.Config, ks *core.Keystore, providerName string, model string, timeout time.Duration) (providerVerificationResult, error) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return providerVerificationResult{}, fmt.Errorf("provider is required")
	}
	pc, ok := cfg.Providers[providerName]
	if !ok {
		return providerVerificationResult{}, fmt.Errorf("provider %q is not configured", providerName)
	}
	if pc.IsLocal {
		return providerVerificationResult{}, fmt.Errorf("provider %q is local; use `roboticus models exercise` for local model health", providerName)
	}
	lookups := core.ProviderKeyLookupNames(providerName, pc.APIKeyRef)
	if !providerLookupConfigured(ks, lookups) {
		return providerVerificationResult{}, fmt.Errorf("provider %q has no configured key in lookup chain: %s", providerName, strings.Join(lookups, ", "))
	}
	model = providerVerificationModel(cfg, providerName, model)
	if model == "" {
		return providerVerificationResult{}, fmt.Errorf("provider %q has no model to verify; pass --model <provider/model>", providerName)
	}
	providerModel := model
	if prefix := providerName + "/"; strings.HasPrefix(providerModel, prefix) {
		providerModel = strings.TrimPrefix(providerModel, prefix)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	oldResolver := llm.KeyResolver
	defer func() { llm.KeyResolver = oldResolver }()
	llm.KeyResolver = func(keystoreKey string) string {
		return ks.GetOrEmpty(keystoreKey)
	}

	client, err := llm.NewClient(&llm.Provider{
		Name:             providerName,
		URL:              pc.URL,
		Format:           llm.APIFormat(pc.Format),
		ChatPath:         pc.ChatPath,
		EmbeddingPath:    pc.EmbeddingPath,
		EmbeddingModel:   pc.EmbeddingModel,
		IsLocal:          pc.IsLocal,
		CostPerInputTok:  pc.CostPerInputToken,
		CostPerOutputTok: pc.CostPerOutputToken,
		AuthHeader:       pc.AuthHeader,
		AuthMode:         pc.AuthMode,
		APIKeyRef:        pc.APIKeyRef,
		ExtraHeaders:     pc.ExtraHeaders,
		TPMLimit:         pc.TPMLimit,
		RPMLimit:         pc.RPMLimit,
		TimeoutSecs:      pc.TimeoutSecs,
		Behavior: llm.ProviderBehavior{
			RequireReasoningContentForToolCalls: pc.Behavior.RequiresReasoningContentForToolCalls(),
			RejectImageContent:                  pc.Behavior.RejectsImageContent(),
			RejectRequiredToolChoice:            pc.Behavior.RejectsRequiredToolChoice(),
		},
	})
	if err != nil {
		return providerVerificationResult{}, err
	}
	temp := 0.0
	_, err = client.Complete(ctx, &llm.Request{
		Model:     providerModel,
		MaxTokens: 4,
		Messages: []llm.Message{{
			Role:    "user",
			Content: "Reply with OK only.",
		}},
		Temperature:      &temp,
		ModelCallTimeout: timeout,
		NoEscalate:       true,
	})
	if err != nil {
		return providerVerificationResult{}, fmt.Errorf("provider verification failed for %s/%s: %w", providerName, providerModel, err)
	}
	return providerVerificationResult{Provider: providerName, Model: providerModel, Status: "ok"}, nil
}

func providerVerificationModel(cfg core.Config, providerName string, model string) string {
	model = strings.TrimSpace(model)
	if model != "" {
		return model
	}
	if strings.HasPrefix(cfg.Models.Primary, providerName+"/") {
		return cfg.Models.Primary
	}
	for _, fallback := range cfg.Models.Fallback {
		if strings.HasPrefix(fallback, providerName+"/") {
			return fallback
		}
	}
	return ""
}

func providerKeystoreStatusRows(cfg core.Config, ks *core.Keystore) ([][]string, int, int) {
	names := make([]string, 0, len(cfg.Providers))
	for name, prov := range cfg.Providers {
		if !prov.IsLocal {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	rows := make([][]string, 0, len(names))
	configured := 0
	for _, name := range names {
		prov := cfg.Providers[name]
		lookups := core.ProviderKeyLookupNames(name, prov.APIKeyRef)
		status := "missing"
		if providerLookupConfigured(ks, lookups) {
			status = "configured"
			configured++
		}
		rows = append(rows, []string{name, status, strings.Join(lookups, ", ")})
	}
	return rows, configured, len(names)
}

func providerLookupConfigured(ks *core.Keystore, lookups []string) bool {
	if ks == nil || !ks.IsUnlocked() {
		return false
	}
	for _, name := range lookups {
		if ks.GetOrEmpty(name) != "" {
			return true
		}
	}
	return false
}

var keystoreListCmd = &cobra.Command{
	Use:   "list",
	Short: "List stored key names (not values)",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
		ks, err := core.OpenKeystoreMachineForConfig(&cfg)
		if err != nil {
			return err
		}

		names := ks.List()
		rows := make([][]string, 0, len(names))
		for _, name := range names {
			rows = append(rows, []string{name})
		}

		if len(names) == 0 {
			printUpdateField("Stored keys", "none")
		} else {
			cmdutil.OutputTable([]string{"Stored Key"}, rows)
		}

		return nil
	},
}

var keystoreSetCmd = &cobra.Command{
	Use:   "set <KEY> [VALUE]",
	Short: "Set or update a provider key or named secret",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := args[0]
		var value string
		if len(args) > 1 {
			value = args[1]
		} else {
			fmt.Printf("Enter value for %s: ", key)
			scanner := bufio.NewScanner(os.Stdin)
			if scanner.Scan() {
				value = strings.TrimSpace(scanner.Text())
			}
			if value == "" {
				return fmt.Errorf("no value provided")
			}
		}

		ks, err := openConfiguredKeystore()
		if err != nil {
			return err
		}
		secretName := keystoreSetName(key)
		if err := ks.Set(secretName, value); err != nil {
			return err
		}
		if err := ks.Save(); err != nil {
			return err
		}
		fmt.Printf("Key %q stored as %q.\n", key, secretName)
		return nil
	},
}

var keystoreGetCmd = &cobra.Command{
	Use:   "get <KEY>",
	Short: "Get the status of a specific key",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := args[0]
		ks, err := openConfiguredKeystore()
		if err != nil {
			return err
		}
		if localKeystoreHasKey(ks, key) {
			fmt.Printf("%s: configured\n", key)
			return nil
		}
		fmt.Printf("%s: not found\n", key)
		return nil
	},
}

var keystoreRemoveCmd = &cobra.Command{
	Use:   "remove <KEY>",
	Short: "Remove a provider key or named secret",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := args[0]
		ks, err := openConfiguredKeystore()
		if err != nil {
			return err
		}
		removed := false
		for _, name := range keystoreLookupNames(key) {
			if err := ks.Delete(name); err == nil {
				removed = true
			}
		}
		if !removed {
			return fmt.Errorf("key %q not found", key)
		}
		if err := ks.Save(); err != nil {
			return err
		}
		fmt.Printf("Key %q removed.\n", key)
		return nil
	},
}

var keystoreImportCmd = &cobra.Command{
	Use:   "import <PATH>",
	Short: "Import keys from a JSON file",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := args[0]
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read file %q: %w", path, err)
		}

		var entries map[string]string
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fmt.Errorf("invalid JSON in %q: %w", path, err)
		}

		ks, err := openConfiguredKeystore()
		if err != nil {
			return err
		}
		rows := [][]string{}
		for key, value := range entries {
			secretName := keystoreSetName(key)
			if err := ks.Set(secretName, value); err != nil {
				fmt.Fprintf(os.Stderr, "  failed to set %q: %v\n", key, err)
				continue
			}
			rows = append(rows, []string{key, secretName})
		}
		if err := ks.Save(); err != nil {
			return err
		}

		if len(rows) > 0 {
			cmdutil.OutputTable([]string{"Key", "Secret Name"}, rows)
		}
		printUpdateField("Imported", fmt.Sprintf("%d keys", len(entries)))
		return nil
	},
}

func providerKeystoreName(key string) string {
	return core.CanonicalProviderKeystoreName(key)
}

func providerKeystoreNames(key string) []string {
	return core.ProviderKeystoreNames(key)
}

func keystoreSetName(key string) string {
	key = strings.TrimSpace(strings.TrimPrefix(key, "keystore:"))
	if isExactSecretName(key) {
		return strings.ToLower(key)
	}
	return providerKeystoreName(key)
}

func keystoreLookupNames(key string) []string {
	key = strings.TrimSpace(strings.TrimPrefix(key, "keystore:"))
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	if key != "" {
		add(key)
		add(strings.ToLower(key))
	}
	for _, name := range providerKeystoreNames(key) {
		add(name)
	}
	return names
}

func isExactSecretName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, "provider_key:") || strings.HasSuffix(lower, "_api_key") {
		return false
	}
	for _, suffix := range []string{"_token", "_password", "_secret", "_path"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func localKeystoreHasKey(ks *core.Keystore, key string) bool {
	for _, name := range keystoreLookupNames(key) {
		if ks.GetOrEmpty(name) != "" {
			return true
		}
	}
	return false
}

func localKeystoreHasProviderKey(ks *core.Keystore, key string) bool {
	for _, name := range providerKeystoreNames(key) {
		if ks.GetOrEmpty(name) != "" {
			return true
		}
	}
	return false
}

func openConfiguredKeystore() (*core.Keystore, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return core.OpenKeystoreMachineForConfig(&cfg)
}

var keystoreRekeyCmd = &cobra.Command{
	Use:   "rekey",
	Short: "Re-encrypt the keystore with a new master key",
	RunE: func(cmd *cobra.Command, args []string) error {
		currentPass := strings.TrimSpace(os.Getenv("ROBOTICUS_MASTER_KEY"))
		newPass := strings.TrimSpace(os.Getenv("ROBOTICUS_NEW_MASTER_KEY"))

		if currentPass == "" {
			fmt.Print("Current passphrase: ")
			scanner := bufio.NewScanner(os.Stdin)
			if scanner.Scan() {
				currentPass = strings.TrimSpace(scanner.Text())
			}
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("failed to read current passphrase: %w", err)
			}
		}
		if currentPass == "" {
			return fmt.Errorf("current passphrase cannot be empty")
		}

		if newPass == "" {
			fmt.Print("New passphrase: ")
			scanner := bufio.NewScanner(os.Stdin)
			if scanner.Scan() {
				newPass = strings.TrimSpace(scanner.Text())
			}
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("failed to read new passphrase: %w", err)
			}
		}
		if newPass == "" {
			return fmt.Errorf("new passphrase cannot be empty")
		}

		confirmPass := strings.TrimSpace(os.Getenv("ROBOTICUS_NEW_MASTER_KEY_CONFIRM"))
		if confirmPass == "" {
			fmt.Print("Confirm new passphrase: ")
			scanner := bufio.NewScanner(os.Stdin)
			if scanner.Scan() {
				confirmPass = strings.TrimSpace(scanner.Text())
			}
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("failed to confirm new passphrase: %w", err)
			}
		}
		if newPass != confirmPass {
			return fmt.Errorf("new passphrases do not match")
		}

		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
		ks, err := core.OpenKeystore(core.KeystoreConfig{
			Path:       filepath.Join(core.InstanceDir(&cfg), "keystore.enc"),
			Passphrase: currentPass,
		})
		if err != nil {
			return fmt.Errorf("failed to open keystore: %w", err)
		}
		if err := ks.Rekey(newPass); err != nil {
			return fmt.Errorf("failed to rekey keystore: %w", err)
		}
		fmt.Println("Keystore re-encrypted with new passphrase.")
		return nil
	},
}

func init() {
	keystoreVerifyProviderCmd.Flags().StringVar(&keystoreVerifyProviderModel, "model", "", "model to verify (defaults to first configured route for the provider)")
	keystoreVerifyProviderCmd.Flags().DurationVar(&keystoreVerifyProviderTimeout, "timeout", 30*time.Second, "provider verification timeout")
	keystoreCmd.AddCommand(
		keystoreStatusCmd,
		keystoreVerifyProviderCmd,
		keystoreListCmd,
		keystoreSetCmd,
		keystoreGetCmd,
		keystoreRemoveCmd,
		keystoreImportCmd,
		keystoreRekeyCmd,
	)
}
