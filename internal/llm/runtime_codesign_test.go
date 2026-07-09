package llm

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsMachOFile(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		bytes []byte
		want  bool
	}{
		{"macho64_le", []byte{0xCF, 0xFA, 0xED, 0xFE, 0, 0, 0, 0}, true}, // thin arm64/x86-64 on disk
		{"macho64_be", []byte{0xFE, 0xED, 0xFA, 0xCF, 0, 0, 0, 0}, true},
		{"macho32_le", []byte{0xCE, 0xFA, 0xED, 0xFE, 0, 0, 0, 0}, true},
		{"fat", []byte{0xCA, 0xFE, 0xBA, 0xBE, 0, 0, 0, 0}, true}, // universal binary
		{"gguf_model", []byte("GGUF\x03\x00\x00\x00"), false},     // a model file must NOT be signed
		{"license_text", []byte("Apache License 2.0"), false},
		{"too_short", []byte{0xCF, 0xFA}, false},
		{"empty", []byte{}, false},
	}
	for _, c := range cases {
		p := filepath.Join(dir, c.name)
		if err := os.WriteFile(p, c.bytes, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := isMachOFile(p)
		if err != nil {
			t.Fatalf("isMachOFile(%s): %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("isMachOFile(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestEnsureRuntimeBinariesSigned_ResignsMachOKeepsRunnable pins the fix for the
// v1.5.0 macOS sidecar incident: an extracted runtime binary whose signature macOS
// rejects at exec (SIGKILL "Code Signature Invalid") must be re-signed ad-hoc so it
// runs. It re-signs a real Mach-O, confirms it still executes and passes codesign,
// and confirms a co-located non-Mach-O file is left untouched.
func TestEnsureRuntimeBinariesSigned_ResignsMachOKeepsRunnable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("codesign is macOS-only; off darwin EnsureRuntimeBinariesSigned is a no-op")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("codesign not available")
	}
	src := "/bin/echo"
	machO, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("no %s to copy: %v", src, err)
	}

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "echo")
	if err := os.WriteFile(bin, machO, 0o755); err != nil {
		t.Fatal(err)
	}
	license := filepath.Join(binDir, "LICENSE")
	if err := os.WriteFile(license, []byte("Apache License 2.0"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := EnsureRuntimeBinariesSigned(binDir); err != nil {
		t.Fatalf("EnsureRuntimeBinariesSigned: %v", err)
	}

	// The Mach-O is re-signed ad-hoc and still runs.
	if out, err := exec.Command(bin, "ok").CombinedOutput(); err != nil {
		t.Fatalf("re-signed binary does not run: %v: %s", err, out)
	}
	if err := exec.Command("codesign", "-v", bin).Run(); err != nil {
		t.Errorf("re-signed binary fails codesign -v: %v", err)
	}
	// The non-Mach-O co-located file is left untouched.
	if b, _ := os.ReadFile(license); string(b) != "Apache License 2.0" {
		t.Errorf("non-Mach-O LICENSE was modified: %q", b)
	}
}

func TestEnsureRuntimeBinariesSigned_NoopOffDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("this asserts the off-darwin no-op")
	}
	if err := EnsureRuntimeBinariesSigned(t.TempDir()); err != nil {
		t.Fatalf("off-darwin must be a no-op, got: %v", err)
	}
}
