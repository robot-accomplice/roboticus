package admin

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"roboticus/cmd/internal/cmdutil"

	"github.com/spf13/cobra"
)

const (
	defaultLogTailLines   = 50
	logFollowPollInterval = 500 * time.Millisecond
)

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Stream or fetch recent log entries",
	Long:  `Fetch recent log entries without using Roboticus REST loopback. Live daemon log streaming requires a non-REST control seam.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		lines, _ := cmd.Flags().GetInt("lines")
		level, _ := cmd.Flags().GetString("level")
		follow, _ := cmd.Flags().GetBool("follow")
		return runLogs(cmd.Context(), lines, level, follow, cmd.OutOrStdout())
	},
}

func runLogs(ctx context.Context, lines int, level string, follow bool, out io.Writer) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return err
	}
	logDir := strings.TrimSpace(cfg.Server.LogDir)
	if logDir == "" {
		return fmt.Errorf("server.log_dir is not configured")
	}
	files, err := localLogFiles(logDir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		if _, err := fmt.Fprintf(out, "No log files found in %s\n", logDir); err != nil {
			return err
		}
		return nil
	}
	if lines <= 0 {
		lines = defaultLogTailLines
	}
	filter := normalizeLogLevel(level)
	path := files[len(files)-1]
	if err := printLogTail(path, lines, filter, out); err != nil {
		return err
	}
	if follow {
		return followLog(ctx, path, filter, out)
	}
	return nil
}

func localLogFiles(logDir string) ([]string, error) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read log dir: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".log") {
			continue
		}
		files = append(files, filepath.Join(logDir, name))
	}
	sort.Slice(files, func(i, j int) bool {
		left, leftErr := os.Stat(files[i])
		right, rightErr := os.Stat(files[j])
		if leftErr != nil || rightErr != nil {
			return files[i] < files[j]
		}
		return left.ModTime().Before(right.ModTime())
	})
	return files, nil
}

func printLogTail(path string, lines int, level string, out io.Writer) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer func() { _ = file.Close() }()

	tail := make([]string, 0, lines)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !matchesLogLevel(line, level) {
			continue
		}
		if len(tail) == lines {
			copy(tail, tail[1:])
			tail[len(tail)-1] = line
			continue
		}
		tail = append(tail, line)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read log file: %w", err)
	}
	for _, line := range tail {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func followLog(ctx context.Context, path string, level string, out io.Writer) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log file for follow: %w", err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return fmt.Errorf("seek log file: %w", err)
	}

	reader := bufio.NewReader(file)
	ticker := time.NewTicker(logFollowPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line, readErr := reader.ReadString('\n')
		if readErr == nil {
			line = strings.TrimRight(line, "\r\n")
			if matchesLogLevel(line, level) {
				if _, err := fmt.Fprintln(out, line); err != nil {
					return err
				}
			}
			continue
		}
		if readErr != io.EOF {
			return fmt.Errorf("follow log file: %w", readErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func normalizeLogLevel(level string) string {
	return strings.ToLower(strings.TrimSpace(level))
}

func matchesLogLevel(line string, level string) bool {
	if level == "" {
		return true
	}
	lower := strings.ToLower(line)
	return strings.Contains(lower, `"level":"`+level+`"`) ||
		strings.Contains(lower, `"level": "`+level+`"`) ||
		strings.Contains(lower, " "+level+" ") ||
		strings.Contains(lower, level+":")
}

func init() {
	logsCmd.Flags().Int("lines", defaultLogTailLines, "number of log lines to fetch")
	logsCmd.Flags().String("level", "", "filter by log level (debug, info, warn, error)")
	logsCmd.Flags().Bool("follow", false, "follow log output in real time")
}
