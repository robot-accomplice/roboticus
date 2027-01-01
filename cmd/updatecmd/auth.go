package updatecmd

import (
	"context"
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/internal/keystore"
	"roboticus/internal/oauth"
)

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Manage provider authentication",
}

var authStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show which providers have API keys configured",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
		if len(cfg.Providers) == 0 {
			fmt.Println("No providers configured.")
			return nil
		}

		ks, ksErr := keystore.OpenKeystoreMachineForConfig(&cfg)
		rows := make([][]string, 0, len(cfg.Providers))
		names := make([]string, 0, len(cfg.Providers))
		for name, provider := range cfg.Providers {
			names = append(names, name)
			_ = provider
		}
		sort.Strings(names)
		for _, name := range names {
			provider := cfg.Providers[name]
			ref := provider.APIKeyRef
			if ref == "" {
				ref = providerKeystoreName(name)
			}
			status := fmt.Sprintf("missing (keystore ref: %s)", ref)
			if ksErr != nil {
				status = fmt.Sprintf("unknown (keystore unavailable: %v)", ksErr)
			} else if ks.GetOrEmpty(ref) != "" || localKeystoreHasProviderKey(ks, name) {
				status = fmt.Sprintf("configured (keystore ref: %s)", ref)
			}
			rows = append(rows, []string{name, status})
		}
		cmdutil.OutputTable([]string{"Provider", "Status"}, rows)
		return nil
	},
}

var authLoginCmd = &cobra.Command{
	Use:   "login <provider>",
	Short: "Authenticate with a provider (API key or OAuth PKCE)",
	Long: `Authenticate with a provider. Supports two modes:

  API Key:    Prompts for a key and stores it in the encrypted keystore.
  OAuth PKCE: For providers with OAuth support (--oauth flag), opens a browser
              for authorization and stores the resulting tokens.

Examples:
  roboticus auth login openai                      # API key prompt
  roboticus auth login anthropic --oauth           # Provider OAuth PKCE flow
  roboticus auth login google-mail --client-id ... # Mint Gmail refresh token
  roboticus auth login google-calendar             # Mint Google Calendar refresh token
  roboticus auth login google                      # Combined Gmail + Calendar OAuth
  roboticus auth login microsoft-mail              # Microsoft 365 IMAP/SMTP OAuth`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		provider := args[0]
		readSecret := func() (string, error) { return cmdutil.ReadSecretLine(cmd.InOrStdin(), nil) }
		if preset, ok := lookupServiceOAuthPreset(provider); ok {
			clientID, _ := cmd.Flags().GetString("client-id")
			port, _ := cmd.Flags().GetInt("port")
			account, _ := cmd.Flags().GetString("account")
			return runServiceOAuthLogin(cmd.Context(), preset, clientID, port, account, readSecret, cmd.OutOrStdout(), nil)
		}
		useOAuth, _ := cmd.Flags().GetBool("oauth")
		if useOAuth {
			return runOAuthLogin(provider)
		}
		return runAPIKeyLogin(provider, readSecret, cmd.OutOrStdout())
	},
}

// runAPIKeyLogin prompts for a provider API key and stores it. The key comes from readSecret, which does
// not echo on a terminal, and is never written to out.
func runAPIKeyLogin(provider string, readSecret func() (string, error), out io.Writer) error {
	_, _ = fmt.Fprintf(out, "Enter API key for %s: ", provider)
	apiKey, err := readSecret()
	_, _ = fmt.Fprintln(out)
	if err != nil {
		return fmt.Errorf("failed to read input: %w", err)
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return fmt.Errorf("API key cannot be empty")
	}

	if err := storeProviderKey(provider, apiKey); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "API key set for provider %q.\n", provider)
	return nil
}

func runOAuthLogin(provider string) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	providerCfg, ok := cfg.Providers[provider]
	if !ok {
		return fmt.Errorf("provider %q is not configured", provider)
	}
	if providerCfg.AuthMode != "oauth" {
		return fmt.Errorf("provider %q does not support OAuth (auth_mode=%q). Use API key login instead", provider, providerCfg.AuthMode)
	}
	if providerCfg.OAuthClientID == "" {
		return fmt.Errorf("provider %q has no OAuth client ID configured", provider)
	}

	// Derive OAuth endpoints from provider URL.
	authURL := providerCfg.URL + "/oauth/authorize"
	tokenURL := providerCfg.URL + "/oauth/token"

	fmt.Printf("Starting OAuth PKCE flow for %s...\n", provider)
	token, err := oauth.RunOAuthPKCEFlow(context.Background(), oauth.OAuthPKCEConfig{
		AuthURL:  authURL,
		TokenURL: tokenURL,
		ClientID: providerCfg.OAuthClientID,
		Scopes:   []string{"read", "write"},
	})
	if err != nil {
		return fmt.Errorf("OAuth flow failed: %w", err)
	}

	if err := storeProviderKey(provider, token.AccessToken); err != nil {
		return fmt.Errorf("failed to store OAuth token: %w", err)
	}

	fmt.Printf("OAuth authentication complete for %q. Token stored in keystore.\n", provider)
	if token.RefreshToken != "" {
		fmt.Println("Refresh token also stored for automatic renewal.")
	}
	return nil
}

var authLogoutCmd = &cobra.Command{
	Use:   "logout <provider>",
	Short: "Remove API key for a provider",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		provider := args[0]
		ks, err := openConfiguredKeystore()
		if err != nil {
			return err
		}
		removed := false
		for _, name := range providerKeystoreNames(provider) {
			if err := ks.Delete(name); err == nil {
				removed = true
			}
		}
		if !removed {
			return fmt.Errorf("provider key %q not found", provider)
		}
		if err := ks.Save(); err != nil {
			return err
		}
		fmt.Printf("API key removed for provider %q.\n", provider)
		return nil
	},
}

func storeProviderKey(provider, key string) error {
	ks, err := openConfiguredKeystore()
	if err != nil {
		return err
	}
	if err := ks.Set(providerKeystoreName(provider), key); err != nil {
		return err
	}
	return ks.Save()
}

func init() {
	authLoginCmd.Flags().Bool("oauth", false, "Use OAuth PKCE flow instead of API key")
	authLoginCmd.Flags().String("client-id", "", "OAuth client ID (overrides roboticus.toml oauth2_client_id for mail/calendar)")
	authLoginCmd.Flags().Int("port", 18788, "Local callback port for OAuth PKCE redirect")
	authLoginCmd.Flags().String("account", "", "Named email account (stores email_<account>_oauth2_* secrets)")
	authCmd.AddCommand(authStatusCmd)
	authCmd.AddCommand(authLoginCmd)
	authCmd.AddCommand(authLogoutCmd)
}
