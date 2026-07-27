package admin

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func newCheckCmd(hidden bool) *cobra.Command {
	return &cobra.Command{
		Use:    "check",
		Short:  "Read-only diagnostics: config, database, provider, and all maintenance domains",
		Hidden: hidden,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck()
		},
	}
}

func runCheck() error {
	allOK := true

	// 1. Config validation.
	fmt.Print("Config... ")
	cfg, cfgErr := cmdutil.LoadConfig()
	if cfgErr != nil {
		fmt.Printf("FAIL: %v\n", cfgErr)
		allOK = false
	} else {
		fmt.Println("OK")
	}

	// 2. Database check.
	fmt.Print("Database... ")
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		fmt.Printf("FAIL: %v\n", err)
		allOK = false
	} else {
		if err := store.Ping(); err != nil {
			fmt.Printf("FAIL: ping error: %v\n", err)
			allOK = false
		} else {
			fmt.Println("OK")
		}
		closeStore()
	}

	// 3. PRIMARY model provider reachability — the route the agent actually uses, with
	//    a real reachability verdict. The old check iterated cfg.Providers in MAP ORDER
	//    and probed an ARBITRARY provider (not the primary), counted ANY HTTP response
	//    (including 401 unauthorized / 402 unfunded) as "OK", and never failed on
	//    WARN/SKIP — so it printed "All checks passed" while the primary was unreachable
	//    or unusable (#1, route-blind/reachability conflation; matched the strixfeind
	//    breaker-closed-while-sidecar-timed-out false green).
	fmt.Print("Primary provider... ")
	pOK, pMsg := checkPrimaryProviderReachable(cfg)
	fmt.Println(pMsg)
	if !pOK {
		allOK = false
	}

	// 4. Maintenance domains — report (read-only) everything `mechanic repair` would
	//    propose (stale skills, dead plugins, config/security/workspace/model-fit), so
	//    `check` is the read-only equivalent of `repair`. Never mutates (Apply=false;
	//    the auto-apply database domain is excluded from the reportable set).
	if !runMaintenanceCheck(&cfg, cfgErr) {
		allOK = false
	}

	if !allOK {
		os.Exit(1)
	}
	fmt.Println("\nAll checks passed.")
	return nil
}

// openStoreForCheck is the seam over cmdutil.OpenStore. The real function opens the
// state DB, which a unit test cannot force to fail; routing through a package-level
// var lets the test drive the store-open failure that used to be swallowed here.
var openStoreForCheck = cmdutil.OpenStore

// runMaintenanceCheck runs the read-only maintenance domain pass and reports whether
// `check` may still pass. It returns false whenever the pass could not be COMPLETED,
// not merely when a domain proposed work.
//
// Every exit from here says something. The previous shape was `if cfgErr == nil { if
// store, _, sErr := OpenStore(); sErr == nil { ... } }`, with no else on either
// condition: a failed store open took no branch, printed nothing, and left allOK
// true, so all thirteen reportable domains were skipped and the command still
// finished with "All checks passed". That is the same false-green this file already
// fixed for the primary provider (see the note on the provider check above): a check
// that silently verifies nothing is worse than one that fails, because it is trusted.
func runMaintenanceCheck(cfg *core.Config, cfgErr error) bool {
	if cfgErr != nil {
		// The config failure is already reported and already fails the run. Naming the
		// consequence still matters: without it, nothing tells the operator WHICH checks
		// were never performed.
		fmt.Println("Maintenance... SKIP (the config did not load, so the domains have no targets to resolve)")
		return false
	}
	store, closeStore, sErr := openStoreForCheck()
	if sErr != nil {
		fmt.Printf("Maintenance... FAIL: no maintenance domain ran, the state database would not open: %v\n", sErr)
		return false
	}
	defer closeStore()

	proposed, mErr := reportMechanicDomains(context.Background(), buildMechanicDeps(store, cfg))
	switch {
	case mErr != nil:
		fmt.Printf("Maintenance... FAIL: %v\n", mErr)
		return false
	case !proposed:
		fmt.Println("Maintenance... OK (no actions proposed)")
	}
	// Proposals are findings, not failures: `check` is read-only diagnostics, and the
	// domain progress writer has already printed each one.
	return true
}

// checkPrimaryProviderReachable probes the provider the PRIMARY model routes to and
// returns an honest verdict: reachable-and-usable (ok), vs unreachable / unauthorized /
// out-of-credit / unconfigured (not ok). For the bundled chat sidecar it requires a
// healthy /health (200); for a configured cloud provider any non-auth/non-credit
// response means the endpoint is reachable, while 401/403 (bad credentials) and 402
// (no credit) are reported as failures because the primary would not actually work.
func checkPrimaryProviderReachable(cfg core.Config) (ok bool, msg string) {
	primary := strings.TrimSpace(cfg.Models.Primary)
	if primary == "" {
		return false, "FAIL (no primary model configured)"
	}
	providerName := primary
	if i := strings.Index(primary, "/"); i >= 0 {
		providerName = primary[:i]
	}

	var url string
	bundled := providerName == llm.SidecarChatProviderName
	if bundled {
		url = llm.SidecarHealthURL(llm.DefaultChatSidecarPort)
	} else {
		prov, found := cfg.Providers[providerName]
		if !found || strings.TrimSpace(prov.URL) == "" {
			return false, fmt.Sprintf("FAIL (primary model %q routes to provider %q, which has no configured URL)", primary, providerName)
		}
		url = prov.URL
	}

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return false, fmt.Sprintf("FAIL (bad URL %s: %v)", url, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if bundled {
			return false, fmt.Sprintf("FAIL (bundled chat sidecar unreachable at %s: %v; is the daemon running? the sidecar starts with it)", url, err)
		}
		return false, fmt.Sprintf("FAIL (primary provider %q unreachable at %s: %v)", providerName, url, err)
	}
	_ = resp.Body.Close()

	if bundled {
		if resp.StatusCode == http.StatusOK {
			return true, "OK (bundled chat sidecar healthy)"
		}
		return false, fmt.Sprintf("FAIL (bundled chat sidecar at %s returned HTTP %d, not healthy)", url, resp.StatusCode)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, fmt.Sprintf("FAIL (primary provider %q reachable but rejected our credentials, HTTP %d; check the API key)", providerName, resp.StatusCode)
	case http.StatusPaymentRequired:
		return false, fmt.Sprintf("FAIL (primary provider %q reachable but out of credit, HTTP 402)", providerName)
	default:
		return true, fmt.Sprintf("OK (%s reachable, HTTP %d)", providerName, resp.StatusCode)
	}
}
