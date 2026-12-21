package browser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateFileInputPaths(t *testing.T) {
	dir := t.TempDir()
	resolved := filepath.Join(dir, "resume.pdf")
	if err := os.WriteFile(resolved, []byte("%PDF-1.4"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateFileInputPaths([]string{resolved}); err != nil {
		t.Errorf("real absolute file must validate: %v", err)
	}
	if err := validateFileInputPaths(nil); err == nil {
		t.Error("empty file list must fail")
	}
	if err := validateFileInputPaths([]string{"resume.pdf"}); err == nil {
		t.Error("relative path must fail")
	}
	if err := validateFileInputPaths([]string{filepath.Join(dir, "missing.pdf")}); err == nil {
		t.Error("missing file must fail")
	}
	if err := validateFileInputPaths([]string{dir}); err == nil {
		t.Error("directory must fail")
	}
	// validateAction routes set_file_input through selector + path checks.
	if err := validateAction(&BrowserAction{Kind: ActionSetFileInput, Selector: "input[type=file]", Files: []string{resolved}}); err != nil {
		t.Errorf("valid set_file_input action rejected: %v", err)
	}
	if err := validateAction(&BrowserAction{Kind: ActionSetFileInput, Selector: "bad{}", Files: []string{resolved}}); err == nil {
		t.Error("bad selector must fail")
	}
}
