// Command codescan is a developer/CI code-quality scanner: it reports legacy
// naming patterns, deprecated function usage, and TODO/FIXME/HACK annotation
// counts across the Go source tree.
//
// It was formerly `roboticus mechanic defrag --mode=code`. It is a build/CI
// tool, not a runtime agent command, so it lives under scripts/ and is run with:
//
//	go run ./scripts/codescan
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func main() {
	if err := run("."); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// scanResult holds the gathered findings from a code-quality scan.
type scanResult struct {
	legacyHits     []string
	deprecatedHits []string
	todoCount      int
	fixmeCount     int
	hackCount      int
	filesScanned   int
}

func run(root string) error {
	fmt.Println("Code quality scan")
	fmt.Println()

	res, err := scanTree(root)
	if err != nil {
		return err
	}
	printScanReport(res)
	return nil
}

// scanTree walks the Go source tree under root, gathering legacy-naming,
// deprecated-usage, and annotation findings. Extracted from run (~120-line cap).
func scanTree(root string) (scanResult, error) {
	legacyPatterns := []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"snake_case exported func", regexp.MustCompile(`func\s+[A-Z][a-z]+_[A-Za-z]`)},
		{"old 'roboticus_' prefix variable", regexp.MustCompile(`\b(roboticus_[a-z_]+)\b`)},
	}

	deprecatedPatterns := []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"direct p.Run() (use pipeline.RunPipeline)", regexp.MustCompile(`\bp\.Run\(`)},
		{"ioutil (deprecated since Go 1.16)", regexp.MustCompile(`"io/ioutil"`)},
	}

	todoPattern := regexp.MustCompile(`(?i)\b(TODO|FIXME|HACK|XXX)\b`)

	var (
		legacyHits     []string
		deprecatedHits []string
		todoCount      int
		fixmeCount     int
		hackCount      int
		filesScanned   int
	)

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "vendor" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		isTest := strings.HasSuffix(path, "_test.go")

		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer func() { _ = f.Close() }()

		filesScanned++
		scanner := bufio.NewScanner(f)
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			line := scanner.Text()

			if !isTest {
				for _, lp := range legacyPatterns {
					if lp.pattern.MatchString(line) {
						legacyHits = append(legacyHits, fmt.Sprintf("  %s:%d  %s", path, lineNum, lp.name))
					}
				}
			}

			for _, dp := range deprecatedPatterns {
				if dp.pattern.MatchString(line) {
					deprecatedHits = append(deprecatedHits, fmt.Sprintf("  %s:%d  %s", path, lineNum, dp.name))
				}
			}

			for _, m := range todoPattern.FindAllString(line, -1) {
				switch strings.ToUpper(m) {
				case "TODO":
					todoCount++
				case "FIXME":
					fixmeCount++
				case "HACK", "XXX":
					hackCount++
				}
			}
		}
		return nil
	})
	if err != nil {
		return scanResult{}, fmt.Errorf("walk failed: %w", err)
	}

	return scanResult{
		legacyHits:     legacyHits,
		deprecatedHits: deprecatedHits,
		todoCount:      todoCount,
		fixmeCount:     fixmeCount,
		hackCount:      hackCount,
		filesScanned:   filesScanned,
	}, nil
}

// printScanReport renders the gathered findings to stdout. Extracted from run
// (~120-line cap).
func printScanReport(res scanResult) {
	fmt.Printf("Scanned %d .go files\n\n", res.filesScanned)

	fmt.Printf("Legacy naming patterns: %d\n", len(res.legacyHits))
	for _, h := range res.legacyHits {
		fmt.Println(h)
	}
	if len(res.legacyHits) > 0 {
		fmt.Println()
	}

	fmt.Printf("Deprecated function usage: %d\n", len(res.deprecatedHits))
	for _, h := range res.deprecatedHits {
		fmt.Println(h)
	}
	if len(res.deprecatedHits) > 0 {
		fmt.Println()
	}

	total := res.todoCount + res.fixmeCount + res.hackCount
	fmt.Printf("Annotations: %d total (TODO=%d, FIXME=%d, HACK/XXX=%d)\n",
		total, res.todoCount, res.fixmeCount, res.hackCount)

	fmt.Println()
	if len(res.legacyHits) == 0 && len(res.deprecatedHits) == 0 && total == 0 {
		fmt.Println("Codebase is clean.")
	} else {
		fmt.Printf("Found %d issues to address.\n", len(res.legacyHits)+len(res.deprecatedHits)+total)
	}
}
