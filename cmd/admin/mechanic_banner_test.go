package admin

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestPrintMechanicBannerRepairMode(t *testing.T) {
	restore := captureStdout(t)
	savedColor := viper.GetString("color")
	t.Cleanup(func() { viper.Set("color", savedColor) })
	viper.Set("color", "never")

	printMechanicBanner(true)
	out := restore()

	if !strings.Contains(out, "|  \\/  |") {
		t.Fatalf("banner missing ASCII art:\n%s", out)
	}
	if !strings.Contains(out, "Performing health checks and repairs...") {
		t.Fatalf("repair banner missing subtitle:\n%s", out)
	}
}

func TestPrintMechanicBannerCheckOnly(t *testing.T) {
	restore := captureStdout(t)
	savedColor := viper.GetString("color")
	t.Cleanup(func() { viper.Set("color", savedColor) })
	viper.Set("color", "never")

	printMechanicBanner(false)
	out := restore()

	if !strings.Contains(out, "|  \\/  |") {
		t.Fatalf("banner missing ASCII art:\n%s", out)
	}
	if strings.Contains(out, "Performing health checks and repairs...") {
		t.Fatalf("check-only banner should not include repair subtitle:\n%s", out)
	}
}

func captureStdout(t *testing.T) func() string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	return func() string {
		os.Stdout = old
		_ = w.Close()
		<-done
		return buf.String()
	}
}
