// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

// warnIfDaemonRunningOnInstance warns (does not block) when a roboticus daemon is live
// on the SAME instance. Batched exercise writes (db.InsertExerciseResults) free the
// SQLite writer lock between chunks, so a concurrent daemon + exercise no longer wedges
// the daemon -- concurrency is safe, not forbidden. But a live daemon still adds host +
// writer contention that can skew latency/quality measurement, so the cleanest baseline
// is still a quiesced host. Detection is per-instance via the PID file, so a daemon on a
// DIFFERENT instance never trips it. (Defense-in-depth alongside the batching fix; the
// older same-model concurrent-run guard in the exercise command is separate.)
func warnIfDaemonRunningOnInstance(cmd *cobra.Command, cfg *core.Config) {
	pidPath := daemon.PIDFilePath(cfg)
	pid, found, err := daemon.ReadPIDFile(pidPath)
	if err != nil || !found || pid <= 0 || !daemon.ProcessIsAlive(pid) {
		return // no live daemon on this instance
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "  NOTE: a roboticus daemon (PID %d) is running on this instance. Batched benchmark writes keep this from wedging the daemon, but host + writer contention can still skew the measurement; stop the daemon (`roboticus daemon stop`) for the cleanest baseline.\n", pid)
}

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
	return fileIsTerminal(os.Stdin)
}

// fileIsTerminal reports whether f is an interactive terminal. It asks the tty driver (isatty),
// not the file mode: /dev/null is also a character device, so a ModeCharDevice check let a
// detached bench (nohup, `ssh -n`, launchd) prompt, read EOF as "no", and abandon the run.
func fileIsTerminal(f *os.File) bool {
	return term.IsTerminal(f.Fd())
}

// printBenchmarkStartingLocalHost announces the local chat host start.
//
// The wait is real work, not slack: a cold start provisions the GGUF and loads several gigabytes
// of weights, which is minutes during which nothing else prints. Announcing it is the difference
// between a run that looks wedged and one that is doing what it said.
func printBenchmarkStartingLocalHost(out io.Writer) {
	_, _ = fmt.Fprintf(out, "\n  Local chat host: starting (a cold start provisions the model and loads weights; this can take several minutes).\n")
}

// noteDivertedErrors reports, once and after the table, that log lines were captured during the
// run and where they went.
//
// The alternative is what used to happen: each line printed itself into the middle of the
// scorecard. One pointer at the end tells the operator the same thing without making a bounded
// warning look like a collapsing application, and without destroying the detail the way
// suppressing the logger would.
func noteDivertedErrors(out io.Writer, count int, logPath string) {
	if count <= 0 {
		return
	}
	_, _ = fmt.Fprintf(out, "\n  %d error(s) were logged during this run; the detail is in %s\n", count, logPath)
}
