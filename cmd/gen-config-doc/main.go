// Command gen-config-doc generates docs/CONFIG.md from the core.Config struct tree (#325).
// The field doc-comments are the single source of truth; run `just gen-config-doc` after any
// config-struct change. Once CONFIG.md is cut over to generated output, a byte-diff drift test
// regenerates and diffs so the doc cannot silently go stale.
//
//	go run ./cmd/gen-config-doc            # print to stdout (review)
//	go run ./cmd/gen-config-doc -write     # write docs/CONFIG.md in place
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	write := flag.Bool("write", false, "write docs/CONFIG.md in place (default: print to stdout)")
	flag.Parse()

	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen-config-doc:", err)
		os.Exit(1)
	}
	out, err := generate(filepath.Join(repoRoot, "internal", "core"))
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
