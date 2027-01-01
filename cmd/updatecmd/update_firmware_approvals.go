// Code organization: part of package updatecmd, split from update_maintenance.go by
// responsibility to honor the ~500-line cap.
package updatecmd

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"

	"github.com/pelletier/go-toml/v2"
)

// The values every generated FIRMWARE.toml carried. Nothing enforced them, so copying them into
// roboticus.toml would turn on gates no operator chose. Only a changed value is copied.
const (
	legacyFirmwareSpendingThreshold   = 50.0
	legacyFirmwareRequireConfirmation = "risky"
)

var (
	approvalsHeaderRe = regexp.MustCompile(`^\s*\[approvals\]\s*(#.*)?$`)
	tableHeaderRe     = regexp.MustCompile(`^\s*\[`)
)

// firmwareApprovals is one FIRMWARE.toml [approvals] table, read for the migration.
type firmwareApprovals struct {
	path         string
	raw          []byte
	spend        float64 // 0 when the value is the default or absent
	confirmation string  // "" when the value is the default or absent
}

// applyFirmwareApprovalsMigration moves FIRMWARE.toml [approvals] into roboticus.toml (KOP-391).
//
// firmwarePaths is in priority order. The first file with a table gives the values. A value that
// roboticus.toml already sets is kept. Every table found is then removed, so the boot advisory stops.
// A level that is not valid in roboticus.toml refuses the whole migration and changes no file: the
// operator's setting must not vanish in silence, and the advisory keeps naming the table.
func applyFirmwareApprovalsMigration(configPath string, firmwarePaths []string) error {
	var found []firmwareApprovals
	for _, path := range firmwarePaths {
		fa, ok, err := readFirmwareApprovals(path)
		if err != nil {
			return err
		}
		if ok {
			found = append(found, fa)
		}
	}
	if len(found) == 0 {
		return nil
	}
	if err := copyApprovalsToConfig(configPath, found[0]); err != nil {
		return err
	}
	for _, fa := range found {
		if err := stripFirmwareApprovals(fa); err != nil {
			return err
		}
	}
	return nil
}

func readFirmwareApprovals(path string) (firmwareApprovals, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return firmwareApprovals{}, false, nil
		}
		return firmwareApprovals{}, false, err
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return firmwareApprovals{}, false, fmt.Errorf("parse %s: %w", path, err)
	}
	table, ok := doc["approvals"].(map[string]any)
	if !ok {
		return firmwareApprovals{}, false, nil
	}
	fa := firmwareApprovals{path: path, raw: data}

	switch v := table["spending_threshold"].(type) {
	case nil:
	case float64:
		fa.spend = v
	case int64:
		fa.spend = float64(v)
	default:
		return fa, false, fmt.Errorf("%s: approvals.spending_threshold %v is not a number", path, v)
	}
	if fa.spend < 0 {
		return fa, false, fmt.Errorf("%s: approvals.spending_threshold %v is below 0", path, fa.spend)
	}
	if fa.spend == legacyFirmwareSpendingThreshold {
		fa.spend = 0
	}

	if v, present := table["require_confirmation"]; present {
		s, _ := v.(string)
		level := strings.ToLower(strings.TrimSpace(s))
		switch {
		case level == legacyFirmwareRequireConfirmation:
		case core.ValidConfirmationLevel(level):
			fa.confirmation = level
		default:
			return fa, false, fmt.Errorf("%s: approvals.require_confirmation %q is not never, caution, dangerous or always; set approvals.require_confirmation in roboticus.toml and remove the [approvals] table from %s", path, v, path)
		}
	}
	return fa, true, nil
}

// copyApprovalsToConfig writes the changed values into roboticus.toml [approvals], after its header,
// or in a new table at the end. A key roboticus.toml already sets is not written.
func copyApprovalsToConfig(configPath string, fa firmwareApprovals) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse %s: %w", configPath, err)
	}
	existing, hasTable := doc["approvals"].(map[string]any)

	var add []string
	if _, set := existing["spend_threshold"]; !set && fa.spend > 0 {
		add = append(add, "spend_threshold = "+strconv.FormatFloat(fa.spend, 'f', -1, 64))
	}
	if _, set := existing["require_confirmation"]; !set && fa.confirmation != "" {
		add = append(add, "require_confirmation = "+strconv.Quote(fa.confirmation))
	}
	if len(add) == 0 {
		return nil
	}
	note := "# Moved from " + fa.path + " by roboticus update (KOP-391)."
	add = append([]string{note}, add...)

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	at := -1
	for i, line := range lines {
		if approvalsHeaderRe.MatchString(line) {
			at = i + 1
			break
		}
	}
	switch {
	case at >= 0:
		lines = append(lines[:at], append(add, lines[at:]...)...)
	case hasTable:
		// The table is written as dotted keys or inline, so there is no header to splice after.
		return fmt.Errorf("%s: [approvals] has no table header; add %s by hand", configPath, strings.Join(add[1:], " and "))
	default:
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = lines[:n-1]
		}
		lines = append(lines, append(append([]string{"", "[approvals]"}, add...), "")...)
	}
	if err := writeMigratedConfig(configPath, []byte(strings.Join(lines, "\n"))); err != nil {
		return err
	}
	cmdutil.PrintNote("Moved approvals from %s to %s: %s", fa.path, configPath, strings.Join(add[1:], ", "))
	return nil
}

// stripFirmwareApprovals removes the [approvals] table from a FIRMWARE.toml, after a backup. The
// rest of the file keeps its text and comments.
func stripFirmwareApprovals(fa firmwareApprovals) error {
	lines := strings.Split(string(fa.raw), "\n")
	out := make([]string, 0, len(lines))
	inTable := false
	for _, line := range lines {
		switch {
		case approvalsHeaderRe.MatchString(line):
			inTable = true
			continue
		case inTable && tableHeaderRe.MatchString(line):
			inTable = false
		}
		if !inTable {
			out = append(out, line)
		}
	}
	info, err := os.Stat(fa.path)
	if err != nil {
		return err
	}
	backupPath := fa.path + ".bak." + time.Now().UTC().Format("20060102-150405")
	if err := os.WriteFile(backupPath, fa.raw, info.Mode().Perm()); err != nil {
		return fmt.Errorf("backup firmware: %w", err)
	}
	if err := os.WriteFile(fa.path, []byte(strings.Join(out, "\n")), info.Mode().Perm()); err != nil {
		return err
	}
	cmdutil.PrintNote("Removed [approvals] from %s (backup %s)", fa.path, backupPath)
	return nil
}
