// APPROVED OFF-PIPELINE LLM CALLER: `roboticus models check --live` sends one minimal
// health probe directly to each provider in the configured fallback chain (KOP-322).
package models

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
)

// ModelChainCheckEntry reports readiness for one entry in models.primary + models.fallbacks (KOP-322).
type ModelChainCheckEntry struct {
	Spec               string   `json:"spec"`
	Role               string   `json:"role"`
	Provider           string   `json:"provider"`
	Model              string   `json:"model"`
	ProviderConfigured bool     `json:"provider_configured"`
	KeyPresent         bool     `json:"key_present"`
	RateConfigured     bool     `json:"rate_configured"`
	BreakerState       string   `json:"breaker_state"`
	LiveStatus         string   `json:"live_status,omitempty"`
	LiveLatencyMs      int64    `json:"live_latency_ms,omitempty"`
	LiveError          string   `json:"live_error,omitempty"`
	Ready              bool     `json:"ready"`
	Issues             []string `json:"issues,omitempty"`
}

// ModelChainCheckReport is the JSON/table output of `roboticus models check`.
type ModelChainCheckReport struct {
	Ready   bool                   `json:"ready"`
	Live    bool                   `json:"live"`
	Entries []ModelChainCheckEntry `json:"entries"`
}

type modelCheckDeps struct {
	pricing      core.Pricing
	keystore     *keystore.Keystore
	breakers     map[string]string
	live         bool
	httpClient   *http.Client
	probeTimeout time.Duration
}

var modelsCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Verify primary and fallback model chain readiness",
	Long: `Verify every entry in models.primary and models.fallbacks without running
a full turn: checks provider config, API key presence in the keystore,
pricing/rate coverage (required by unattended spend guards), and circuit
breaker state. With --live, sends one minimal completion request per entry.
Exits 1 if any entry is not ready.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		live, _ := cmd.Flags().GetBool("live")
		asJSON, _ := cmd.Flags().GetBool("json")
		if viper.GetBool("json") {
			asJSON = true
		}

		configDir := ""
		if p, pErr := cmdutil.EffectiveConfigPathAbs(); pErr == nil && p != "" {
			configDir = filepath.Dir(p)
		}
		pricing, err := core.LoadPricing(configDir)
		if err != nil {
			return fmt.Errorf("load pricing catalog: %w", err)
		}
		ks, _ := keystore.OpenKeystoreMachineForConfig(&cfg)
		breakers := fetchLiveBreakerStates(commandContext(cmd))

		report := evaluateModelChain(commandContext(cmd), &cfg, modelCheckDeps{
			pricing:      pricing,
			keystore:     ks,
			breakers:     breakers,
			live:         live,
			probeTimeout: 15 * time.Second,
		})
		if asJSON {
			cmdutil.PrintJSON(report)
		} else {
			renderModelChainCheckReport(cmd.OutOrStdout(), report)
		}
		if !report.Ready {
			return fmt.Errorf("one or more entries in the model fallback chain are not ready")
		}
		return nil
	},
}

func evaluateModelChain(ctx context.Context, cfg *core.Config, deps modelCheckDeps) ModelChainCheckReport {
	report := ModelChainCheckReport{
		Ready:   true,
		Live:    deps.live,
		Entries: make([]ModelChainCheckEntry, 0, 1+len(cfg.Models.Fallback)),
	}
	type specItem struct {
		role string
		spec string
	}
	var specs []specItem
	if p := strings.TrimSpace(cfg.Models.Primary); p != "" {
		specs = append(specs, specItem{role: "primary", spec: p})
	}
	for _, fb := range cfg.Models.Fallback {
		if s := strings.TrimSpace(fb); s != "" {
			specs = append(specs, specItem{role: "fallback", spec: s})
		}
	}
	if len(specs) == 0 {
		report.Ready = false
		return report
	}

	for _, item := range specs {
		entry := evaluateModelChainEntry(ctx, cfg, item.role, item.spec, deps)
		if !entry.Ready {
			report.Ready = false
		}
		report.Entries = append(report.Entries, entry)
	}
	return report
}

func evaluateModelChainEntry(ctx context.Context, cfg *core.Config, role, spec string, deps modelCheckDeps) ModelChainCheckEntry {
	provider, model, hasSlash := strings.Cut(spec, "/")
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	entry := ModelChainCheckEntry{
		Spec:         spec,
		Role:         role,
		Provider:     provider,
		Model:        model,
		BreakerState: "unknown",
		Ready:        true,
	}
	if !hasSlash || provider == "" || model == "" {
		entry.Ready = false
		entry.Issues = append(entry.Issues, "invalid model spec (expected provider/model)")
		return entry
	}

	pCfg, ok := cfg.Providers[provider]
	if !ok || strings.TrimSpace(pCfg.URL) == "" {
		entry.ProviderConfigured = false
		entry.Ready = false
		entry.Issues = append(entry.Issues, fmt.Sprintf("provider %q is not configured with a URL", provider))
		return entry
	}
	entry.ProviderConfigured = true

	apiKey := resolveProviderKeyForCheck(provider, pCfg, deps.keystore)
	if pCfg.IsLocal || apiKey != "" {
		entry.KeyPresent = true
	} else {
		entry.KeyPresent = false
		entry.Ready = false
		entry.Issues = append(entry.Issues, fmt.Sprintf("API key missing in keystore for provider %q", provider))
	}

	inRate, outRate, priced := deps.pricing.For(provider)
	if pCfg.IsLocal || strings.TrimSpace(pCfg.UnmeteredReason) != "" || (priced && (inRate > 0 || outRate > 0)) {
		entry.RateConfigured = true
	} else {
		entry.RateConfigured = false
		entry.Ready = false
		entry.Issues = append(entry.Issues, fmt.Sprintf("no per-token rate in pricing catalog (and no unmetered_reason) for provider %q", provider))
	}

	if deps.breakers != nil {
		if st, ok := deps.breakers[provider]; ok && st != "" {
			entry.BreakerState = st
		}
	}
	if strings.EqualFold(entry.BreakerState, "open") {
		entry.Ready = false
		entry.Issues = append(entry.Issues, fmt.Sprintf("circuit breaker is open for provider %q", provider))
	}

	if deps.live && entry.ProviderConfigured && entry.KeyPresent {
		probeLiveChainEntry(ctx, provider, model, pCfg, apiKey, deps, &entry)
	}
	return entry
}

func resolveProviderKeyForCheck(provider string, pCfg core.ProviderConfig, ks *keystore.Keystore) string {
	if ks == nil || !ks.IsUnlocked() {
		return ""
	}
	if ref := strings.TrimSpace(pCfg.APIKeyRef); ref != "" {
		if val := strings.TrimSpace(ks.GetOrEmpty(ref)); val != "" {
			return val
		}
	}
	for _, name := range core.ProviderKeystoreNames(provider) {
		if val := strings.TrimSpace(ks.GetOrEmpty(name)); val != "" {
			return val
		}
	}
	return ""
}

func probeLiveChainEntry(ctx context.Context, provider, model string, pCfg core.ProviderConfig, apiKey string, deps modelCheckDeps, entry *ModelChainCheckEntry) {
	timeout := deps.probeTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	format := llm.APIFormat(strings.TrimSpace(pCfg.Format))
	if format == "" {
		format = llm.FormatOpenAI
	}
	prov := llm.WithKeyResolverFor(llm.Provider{
		Name:         provider,
		URL:          pCfg.URL,
		Format:       format,
		ChatPath:     pCfg.ChatPath,
		IsLocal:      pCfg.IsLocal,
		AuthHeader:   pCfg.AuthHeader,
		ExtraHeaders: pCfg.ExtraHeaders,
	}, func(string) string { return apiKey })
	var (
		client *llm.Client
		err    error
	)
	if deps.httpClient != nil {
		client, err = llm.NewClientWithHTTP(&prov, deps.httpClient)
	} else {
		client, err = llm.NewClient(&prov)
	}
	if err != nil {
		entry.LiveStatus = "error"
		entry.LiveError = err.Error()
		entry.Ready = false
		entry.Issues = append(entry.Issues, "live client init failed: "+err.Error())
		return
	}
	start := time.Now()
	_, err = client.Complete(probeCtx, &llm.Request{
		Model:     model,
		MaxTokens: 1,
		Messages:  []llm.Message{{Role: "user", Content: "ping"}},
	})
	entry.LiveLatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		entry.LiveStatus = "error"
		entry.LiveError = err.Error()
		entry.Ready = false
		entry.Issues = append(entry.Issues, "live probe failed: "+err.Error())
		return
	}
	entry.LiveStatus = "ok"
}

func fetchLiveBreakerStates(ctx context.Context) map[string]string {
	client, err := cmdutil.DaemonControlClient()
	if err != nil {
		return nil
	}
	raw, err := client.BreakerStatus(ctx)
	if err != nil {
		return nil
	}
	breakers, ok := raw["breakers"].([]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(breakers))
	for _, item := range breakers {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		state, _ := m["state"].(string)
		if name != "" && state != "" {
			out[name] = state
		}
	}
	return out
}

func renderModelChainCheckReport(w io.Writer, report ModelChainCheckReport) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if report.Live {
		_, _ = fmt.Fprintln(tw, "ROLE\tSPEC\tCFG\tKEY\tRATE\tBREAKER\tLIVE\tREADY")
	} else {
		_, _ = fmt.Fprintln(tw, "ROLE\tSPEC\tCFG\tKEY\tRATE\tBREAKER\tREADY")
	}
	for _, e := range report.Entries {
		if report.Live {
			liveCell := "-"
			if e.LiveStatus == "ok" {
				liveCell = fmt.Sprintf("ok (%dms)", e.LiveLatencyMs)
			} else if e.LiveStatus != "" {
				liveCell = e.LiveStatus
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				e.Role, e.Spec, boolYesNo(e.ProviderConfigured), boolYesNo(e.KeyPresent),
				boolYesNo(e.RateConfigured), e.BreakerState, liveCell, boolYesNo(e.Ready))
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				e.Role, e.Spec, boolYesNo(e.ProviderConfigured), boolYesNo(e.KeyPresent),
				boolYesNo(e.RateConfigured), e.BreakerState, boolYesNo(e.Ready))
		}
	}
	_ = tw.Flush()
	for _, e := range report.Entries {
		for _, issue := range e.Issues {
			_, _ = fmt.Fprintf(w, "  ! %s: %s\n", e.Spec, issue)
		}
	}
}

func boolYesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
