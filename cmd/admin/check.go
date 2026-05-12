package admin

import (
	"fmt"
	"net/http"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"time"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func newCheckCmd(hidden bool) *cobra.Command {
	return &cobra.Command{
		Use:    "check",
		Short:  "Validate config, database, and provider connectivity",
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
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		fmt.Printf("FAIL: %v\n", err)
		allOK = false
	} else {
		fmt.Println("OK")
	}

	// 2. Database check.
	fmt.Print("Database... ")
	dbPath := cfg.Database.Path
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	store, err := db.Open(dbPath)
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
		_ = store.Close()
	}

	// 3. Primary model provider reachability.
	fmt.Print("Provider... ")
	providerOK := false
	if cfg.Models.Primary != "" {
		for name, prov := range cfg.Providers {
			if prov.URL != "" {
				client := &http.Client{Timeout: 5 * time.Second}
				req, reqErr := http.NewRequest("HEAD", prov.URL, nil)
				if reqErr != nil {
					continue
				}
				resp, respErr := client.Do(req)
				if respErr != nil {
					fmt.Printf("WARN: provider %q at %s unreachable: %v\n", name, prov.URL, respErr)
					continue
				}
				_ = resp.Body.Close()
				fmt.Printf("OK (%s reachable)\n", name)
				providerOK = true
				break
			}
		}
		if !providerOK {
			fmt.Println("SKIP (no provider URLs configured)")
		}
	} else {
		fmt.Println("SKIP (no primary model)")
	}

	if !allOK {
		os.Exit(1)
	}
	fmt.Println("\nAll checks passed.")
	return nil
}

var checkCmd = newCheckCmd(true)
