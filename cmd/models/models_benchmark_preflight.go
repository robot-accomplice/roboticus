// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

func confirmBenchmarkQuiescedEnvironment(cmd *cobra.Command, assumeQuiesced bool) error {
	out := cmd.OutOrStdout()
	if err := printBenchmarkPreflight(out); err != nil {
		return fmt.Errorf("write benchmark quiescence warning: %w", err)
	}
	if assumeQuiesced || truthyEnv("ROBOTICUS_ASSUME_QUIESCED") {
		if err := printBenchmarkField(out, "Confirmation", "ROBOTICUS_ASSUME_QUIESCED/--assume-quiesced set; continuing without interactive confirmation."); err != nil {
			return fmt.Errorf("write benchmark quiescence warning: %w", err)
		}
		return nil
	}
	if !stdinIsTerminal() {
		return fmt.Errorf("interactive confirmation required before benchmarking; re-run from a terminal and answer yes, or pass --assume-quiesced / set ROBOTICUS_ASSUME_QUIESCED=1 only after intentionally quiescing the host")
	}
	if _, err := fmt.Fprint(out, "\n  Proceed with host quiesced? [y/N] "); err != nil {
		return fmt.Errorf("write benchmark quiescence prompt: %w", err)
	}
	reader := bufio.NewReader(cmd.InOrStdin())
	answer, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read benchmark confirmation: %w", err)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer == "y" || answer == "yes" {
		return nil
	}
	return fmt.Errorf("benchmark aborted before exercising models")
}

func printBenchmarkPreflight(out io.Writer) error {
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := printBenchmarkSectionTitle(out, "Resource contention warning"); err != nil {
		return err
	}
	if err := printBenchmarkField(out, "Recommended", "quiesce agents/daemons, model servers, browser automation, indexing, builds, and CPU/GPU/disk-heavy jobs."); err != nil {
		return err
	}
	if err := printBenchmarkField(out, "Impact", "quality, latency, model-route attribution, and host telemetry are only meaningful on a quiet host."); err != nil {
		return err
	}
	return printBenchmarkField(out, "Local models", "contention can increase timeouts and materially lower measured quality.")
}

func printBenchmarkSectionTitle(out io.Writer, title string) error {
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLISectionLine("  ", title))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out)
	return err
}

func printBenchmarkField(out io.Writer, label, value string) error {
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLIFieldLine(benchmarkFieldIndent, label, value, benchmarkFieldLabelWidth))
	return err
}

func truthyEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "y":
		return true
	default:
		return false
	}
}

func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
