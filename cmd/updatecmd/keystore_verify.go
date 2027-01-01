// Code organization: part of package updatecmd, split from keystore.go (~500-line cap).
package updatecmd

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
)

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
		ks, err := keystore.OpenKeystoreMachineForConfig(&cfg)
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

func verifyProviderAccess(ctx context.Context, cfg core.Config, ks *keystore.Keystore, providerName string, model string, timeout time.Duration) (providerVerificationResult, error) {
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

	// The one caller that genuinely needs a SCOPED swap: it verifies a specific keystore entry and
	// must leave the process resolver as it found it. WithKeyResolver hands back the restore, so
	// forgetting it is no longer a thing that can be done silently -- which is how the other four
	// sites came to reassign a global and never put it back.
	defer llm.WithKeyResolver(func(keystoreKey string) string { return ks.GetOrEmpty(keystoreKey) })()

	client, err := llm.NewClient(&llm.Provider{
		Name:           providerName,
		URL:            pc.URL,
		Format:         llm.APIFormat(pc.Format),
		ChatPath:       pc.ChatPath,
		EmbeddingPath:  pc.EmbeddingPath,
		EmbeddingModel: pc.EmbeddingModel,
		IsLocal:        pc.IsLocal,
		AuthHeader:     pc.AuthHeader,
		AuthMode:       pc.AuthMode,
		APIKeyRef:      pc.APIKeyRef,
		ExtraHeaders:   pc.ExtraHeaders,
		TPMLimit:       pc.TPMLimit,
		RPMLimit:       pc.RPMLimit,
		TimeoutSecs:    pc.TimeoutSecs,
		Behavior: llm.ProviderBehavior{
			RequireReasoningContentForToolCalls: pc.Behavior.RequiresReasoningContentForToolCalls(),
			RejectImageContent:                  pc.Behavior.RejectsImageContent(),
			RejectRequiredToolChoice:            pc.Behavior.RejectsRequiredToolChoice(),
		},
	})
	if err != nil {
		return providerVerificationResult{}, err
	}
	temp := llm.DeterministicTemperature
	// APPROVED OFF-PIPELINE LLM CALLER: an operator CLI probe that checks one keystore
	// entry can reach its provider. It sends a fixed 4-token prompt, has no tools or
	// memory, and its only output is pass or fail.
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
