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
//
// The sample Mach-O is a probe we `go build` ourselves — NOT a copy of a system
// binary like /bin/echo. A SIP platform binary that is copied and ad-hoc re-signed is
// SIGKILLed at exec on a strict macOS (as the CI runner is), which is a property of
// platform-binary validation, not of the re-signing under test: the runtime binaries
// this signs (llama-server + dylibs) are ordinary third-party Mach-O, which ad-hoc
// re-signing makes runnable. Using /bin/echo made the test fail on CI for the wrong
// reason.
func TestEnsureRuntimeBinariesSigned_ResignsMachOKeepsRunnable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("codesign is macOS-only; off darwin EnsureRuntimeBinariesSigned is a no-op")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("codesign not available")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not available to build the probe binary")
	}

	binDir := t.TempDir()
	// Build a genuine, non-platform Mach-O we own.
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(src, []byte("package main\nfunc main() { println(\"ok\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(binDir, "probe")
	if out, err := exec.Command(goBin, "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build probe binary: %v: %s", err, out)
	}
	license := filepath.Join(binDir, "LICENSE")
	if err := os.WriteFile(license, []byte("Apache License 2.0"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := EnsureRuntimeBinariesSigned(binDir); err != nil {
		t.Fatalf("EnsureRuntimeBinariesSigned: %v", err)
	}

	// The Mach-O is re-signed ad-hoc and still runs.
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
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
