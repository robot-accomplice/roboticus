// Command gen-config-doc generates docs/CONFIG.md from the core.Config struct tree (#325).
// The field doc-comments are the single source of truth; run `just gen-config-doc` after any
// config-struct change. Once CONFIG.md is cut over to generated output, a byte-diff drift test
// regenerates and diffs so the doc cannot silently go stale.
//
//	go run ./cmd/gen-config-doc            # print to stdout (review)
//	go run ./cmd/gen-config-doc -write     # write docs/CONFIG.md in place
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	write := flag.Bool("write", false, "write docs/CONFIG.md in place (default: print to stdout)")
	fieldsJSON := flag.Bool("fields-json", false, "emit the field manifest (toml path -> Go field + source location) as JSON")
	migrate := flag.String("migrate-proposal", "", "one-time migration: read a hand-authored CONFIG.md and propose doc-comments for fields that lack one (prints a proposal; writes nothing)")
	migrateApply := flag.String("migrate-apply", "", "one-time migration: INSERT the proposed doc-comments into the config source files (REVIEW-flagged drafts are skipped)")
	flag.Parse()

	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen-config-doc:", err)
		os.Exit(1)
	}
	coreDir := filepath.Join(repoRoot, "internal", "core")

	if *migrateApply != "" {
		if merr := runMigrationApply(coreDir, *migrateApply); merr != nil {
			fmt.Fprintln(os.Stderr, "gen-config-doc:", merr)
			os.Exit(1)
		}
		return
	}

	if *migrate != "" {
		if merr := runMigrationProposal(coreDir, *migrate); merr != nil {
			fmt.Fprintln(os.Stderr, "gen-config-doc:", merr)
			os.Exit(1)
		}
		return
	}

	// The field manifest is the JOIN KEY for the one-time CONFIG.md -> doc-comment migration:
	// it pairs every config field's full TOML path with the Go declaration to enrich (#325 Task 4).
	if *fieldsJSON {
		recs, rerr := collectFieldRecords(coreDir)
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "gen-config-doc:", rerr)
			os.Exit(1)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if eerr := enc.Encode(recs); eerr != nil {
			fmt.Fprintln(os.Stderr, "gen-config-doc:", eerr)
			os.Exit(1)
		}
		return
	}

	out, err := generate(coreDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen-config-doc:", err)
		os.Exit(1)
	}
	if *write {
		dest := filepath.Join(repoRoot, "docs", "CONFIG.md")
		if err := os.WriteFile(dest, []byte(out), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "gen-config-doc:", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "wrote", dest)
		return
	}
	fmt.Print(out)
}

// findRepoRoot walks up from the working directory to the module root (dir with go.mod).
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", dir)
		}
		dir = parent
	}
}
