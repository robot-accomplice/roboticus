// Code organization: part of package updatecmd. `provider balance` reports
// remaining account credit via the provider's configured balance_path, using
// the in-process keystore key (same resolver as `keystore verify-provider`).
// The key is used only to build the Authorization header; it is never printed.
package updatecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

var providerBalanceTimeout time.Duration

var providerCmd = &cobra.Command{
	Use:   "provider",
	Short: "Provider account operations",
}

var providerBalanceCmd = &cobra.Command{
	Use:   "balance <PROVIDER>",
	Short: "Show remaining account credit for a provider",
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
		report, err := fetchProviderBalanceReport(cmd.Context(), cfg, ks, args[0], providerBalanceTimeout)
		if err != nil {
			return err
		}
		fmt.Print(report)
		return nil
	},
}

// fetchProviderBalanceReport resolves the provider's balance endpoint and its
// in-process key, calls the endpoint, and renders a human report. HTTP-status
// failures are surfaced (fail loud), not swallowed.
func fetchProviderBalanceReport(ctx context.Context, cfg core.Config, ks *keystore.Keystore, providerName string, timeout time.Duration) (string, error) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return "", fmt.Errorf("provider is required")
	}
	pc, ok := cfg.Providers[providerName]
	if !ok {
		return "", fmt.Errorf("provider %q is not configured", providerName)
	}
	if pc.IsLocal {
		return "", fmt.Errorf("provider %q is local; local providers have no account balance", providerName)
	}
	if strings.TrimSpace(pc.BalancePath) == "" {
		return "", fmt.Errorf("provider %q does not support balance lookups (no balance_path configured)", providerName)
	}
	key := ""
	for _, name := range core.ProviderKeyLookupNames(providerName, pc.APIKeyRef) {
		if v := ks.GetOrEmpty(name); v != "" {
			key = v
			break
		}
	}
	if key == "" {
		return "", fmt.Errorf("provider %q has no configured key in keystore", providerName)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	body, status, err := getProviderBalance(ctx, pc.URL, pc.BalancePath, key, timeout)
	if err != nil {
		return "", fmt.Errorf("balance request to %q failed: %w", providerName, err)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "", fmt.Errorf("balance request to %q rejected (HTTP %d): key not authorized", providerName, status)
	case status != http.StatusOK:
		return "", fmt.Errorf("balance request to %q returned HTTP %d: %s", providerName, status, strings.TrimSpace(string(body)))
	}
	return formatBalanceReport(providerName, body), nil
}

// getProviderBalance performs the authenticated GET against <url><balancePath>.
// Auth is bearer-token, matching the OpenAI-format providers that expose a
// balance endpoint (DeepSeek). The response body is capped to guard against a
// misbehaving endpoint.
func getProviderBalance(ctx context.Context, baseURL, balancePath, key string, timeout time.Duration) ([]byte, int, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/" + strings.TrimLeft(strings.TrimSpace(balancePath), "/")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// providerBalanceResponse is the OpenAI-style balance shape (DeepSeek):
// {is_available, balance_infos:[{currency,total_balance,...}]}.
type providerBalanceResponse struct {
	IsAvailable  bool `json:"is_available"`
	BalanceInfos []struct {
		Currency        string `json:"currency"`
		TotalBalance    string `json:"total_balance"`
		GrantedBalance  string `json:"granted_balance"`
		ToppedUpBalance string `json:"topped_up_balance"`
	} `json:"balance_infos"`
}

// formatBalanceReport renders the balance body. An unrecognized shape falls back
// to the raw JSON so the operator still sees the ground truth rather than a
// silently-empty report.
func formatBalanceReport(providerName string, body []byte) string {
	var parsed providerBalanceResponse
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.BalanceInfos) == 0 {
		return fmt.Sprintf("Provider    %s\nBalance     (unrecognized response; raw below)\n%s\n",
			providerName, strings.TrimSpace(string(body)))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Provider    %s\n", providerName)
	serving := "no"
	if parsed.IsAvailable {
		serving = "yes"
	}
	fmt.Fprintf(&b, "Serving     %s\n", serving)
	for _, info := range parsed.BalanceInfos {
		fmt.Fprintf(&b, "Balance     %s %s (granted %s, topped-up %s)\n",
			info.TotalBalance, info.Currency, info.GrantedBalance, info.ToppedUpBalance)
	}
	return b.String()
}

func init() {
	providerBalanceCmd.Flags().DurationVar(&providerBalanceTimeout, "timeout", 30*time.Second, "balance request timeout")
	providerCmd.AddCommand(providerBalanceCmd)
}
