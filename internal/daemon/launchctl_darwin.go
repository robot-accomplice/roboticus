//go:build darwin

// launchctl_darwin.go provides the macOS-specific launchctl invocation
// used by the v1.0.6 daemon-stop fallback. Lives in its own build-
// tagged file so the import of os/exec doesn't pollute non-Darwin
// builds, and so the kardianos `launchctl unload` legacy code path
// stays untouched on non-macOS platforms (Linux uses systemctl,
// Windows uses SCM, both already handled inside kardianos itself).

package daemon

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"

	"roboticus/internal/core"
	"path/filepath"
	"slices"
	"strings"
)

var runLaunchctl = defaultRunLaunchctl
var macOSSystemLaunchDaemonDir = "/Library/LaunchDaemons"

// defaultRunLaunchctl invokes the launchctl binary with the given args and
// returns a clean error containing the captured stderr on non-zero
// exit. The error message is what isLaunchctlNotLoaded inspects to
// distinguish "service not present in this domain" (a successful
// no-op) from a real failure.
func defaultRunLaunchctl(args ...string) error {
	cmd := exec.Command(core.ResolveSystemBinary("launchctl"), args...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	stderr := strings.TrimSpace(string(out))
	if stderr == "" {
		return fmt.Errorf("launchctl %s: %w", strings.Join(args, " "), err)
	}
	return fmt.Errorf("launchctl %s: %s (%w)", strings.Join(args, " "), stderr, err)
}

func macOSUserLaunchAgentPath(serviceName string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("resolve user home for LaunchAgent: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", serviceName+".plist"), nil
}

func macOSUserLaunchDomain(serviceName string) string {
	return fmt.Sprintf("gui/%d/%s", os.Geteuid(), serviceName)
}

func installMacOSUserLaunchAgent(cfg *serviceConfigSnapshot, plistPath string) error {
	if cfg == nil {
		return fmt.Errorf("missing service config snapshot")
	}
	if strings.TrimSpace(plistPath) == "" {
		return fmt.Errorf("missing LaunchAgent plist path")
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	args := append([]string{exe}, cfg.Arguments...)
	outPath, errPath := macOSUserLaunchLogPaths()
	plist, err := renderMacOSLaunchAgentPlist(cfg.Name, args, cfg.EnvVars, outPath, errPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return err
	}
	return nil
}

func uninstallMacOSUserLaunchAgent(serviceName string) error {
	plistPath, err := macOSUserLaunchAgentPath(serviceName)
	if err != nil {
		return err
	}
	_ = runLaunchctl("bootout", macOSUserLaunchDomain(serviceName))
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func startMacOSUserLaunchAgent(serviceName string) error {
	plistPath, err := macOSUserLaunchAgentPath(serviceName)
	if err != nil {
		return err
	}
	if _, err := os.Stat(plistPath); err != nil {
		if os.IsNotExist(err) {
			legacyPath := filepath.Join(macOSSystemLaunchDaemonDir, serviceName+".plist")
			if _, legacyErr := os.Stat(legacyPath); legacyErr == nil {
				return fmt.Errorf("user LaunchAgent plist not installed at %s; legacy system LaunchDaemon exists at %s. Run `roboticus daemon install` as your user to create the LaunchAgent, and use `sudo roboticus daemon uninstall` or `sudo launchctl bootout system/%s` only if you intend to remove the legacy system service", plistPath, legacyPath, serviceName)
			}
		}
		return fmt.Errorf("LaunchAgent plist not installed at %s: %w", plistPath, err)
	}
	domain := macOSUserLaunchDomain(serviceName)
	if err := runLaunchctl("bootstrap", strings.TrimSuffix(domain, "/"+serviceName), plistPath); err != nil && !launchctlAlreadyLoaded(err) {
		return err
	}
	if err := runLaunchctl("kickstart", "-k", domain); err != nil {
		return err
	}
	return nil
}

func launchctlAlreadyLoaded(err error) bool {
	if err == nil {
		return false
	}
	return containsCaseInsensitive(err.Error(), "service is already loaded") ||
		containsCaseInsensitive(err.Error(), "Bootstrap failed: 5")
}

func macOSUserLaunchLogPaths() (string, string) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "/tmp/roboticus.out.log", "/tmp/roboticus.err.log"
	}
	logDir := filepath.Join(home, ".roboticus", "logs")
	_ = os.MkdirAll(logDir, 0o700)
	return filepath.Join(logDir, "launchd.out.log"), filepath.Join(logDir, "launchd.err.log")
}

func renderMacOSLaunchAgentPlist(label string, args []string, env map[string]string, outPath, errPath string) (string, error) {
	if strings.TrimSpace(label) == "" {
		return "", fmt.Errorf("missing launchd label")
	}
	if len(args) == 0 {
		return "", fmt.Errorf("missing launchd ProgramArguments")
	}
	var b strings.Builder
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	plistKeyString(&b, "Label", label)
	plistKeyBool(&b, "RunAtLoad", false)
	plistKeyBool(&b, "KeepAlive", true)
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range args {
		b.WriteString("\t\t<string>")
		appendEscapedXML(&b, arg)
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n")
	if len(env) > 0 {
		keys := make([]string, 0, len(env))
		for key := range env {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, key := range keys {
			plistKeyString(&b, key, env[key])
		}
		b.WriteString("\t</dict>\n")
	}
	if strings.TrimSpace(outPath) != "" {
		plistKeyString(&b, "StandardOutPath", outPath)
	}
	if strings.TrimSpace(errPath) != "" {
		plistKeyString(&b, "StandardErrorPath", errPath)
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String(), nil
}

func plistKeyString(b *strings.Builder, key, value string) {
	b.WriteString("\t<key>")
	appendEscapedXML(b, key)
	b.WriteString("</key>\n\t<string>")
	appendEscapedXML(b, value)
	b.WriteString("</string>\n")
}

func appendEscapedXML(b *strings.Builder, value string) {
	if err := xml.EscapeText(b, []byte(value)); err != nil {
		panic(fmt.Sprintf("escape XML into strings.Builder: %v", err))
	}
}

func plistKeyBool(b *strings.Builder, key string, value bool) {
	b.WriteString("\t<key>")
	appendEscapedXML(b, key)
	if value {
		b.WriteString("</key>\n\t<true/>\n")
	} else {
		b.WriteString("</key>\n\t<false/>\n")
	}
}
