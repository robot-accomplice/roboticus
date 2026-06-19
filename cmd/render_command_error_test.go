package cmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// TestRenderCommandError_StandsAlone pins the CLI design language for command
// errors: the error line is preceded and followed by a blank line so it never
// butts against the command's own output or the usage block, and the usage still
// follows. This is the systemic enforcement point for every command error.
func TestRenderCommandError_StandsAlone(t *testing.T) {
	viper.Set("color", "never")
	defer viper.Set("color", "auto")

	cmd := &cobra.Command{Use: "demo"}
	var buf bytes.Buffer
	cmd.SetErr(&buf)
	cmd.SetOut(&buf)

	renderCommandError(cmd, errors.New("start failed: boom"))

	got := buf.String()
	if !strings.HasPrefix(got, "\nError: start failed: boom\n\n") {
		t.Errorf("error must stand alone (blank line before, the line, blank line after);\ngot: %q", got)
	}
	if !strings.Contains(got, "Usage:") {
		t.Errorf("usage block should follow the error; got: %q", got)
	}
}

// TestRenderCommandError_RedWhenColorEnabled pins that the error line is rendered
// in the error (red) color when color is enabled.
func TestRenderCommandError_RedWhenColorEnabled(t *testing.T) {
	viper.Set("color", "always")
	defer viper.Set("color", "auto")

	cmd := &cobra.Command{Use: "demo"}
	var buf bytes.Buffer
	cmd.SetErr(&buf)

	renderCommandError(cmd, errors.New("boom"))

	if !strings.Contains(buf.String(), "\x1b[") {
		t.Errorf("error line must carry color escapes when color is enabled; got: %q", buf.String())
	}
}
