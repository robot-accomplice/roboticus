package updatecmd

import "testing"

// TestBundledRuntimeFileMode pins the install/upgrade exec-bit fix: any file the
// runtime archive lands under bin/ is a binary and must be 0755, or the supervisor's
// spawn fails "permission denied" and the local runtime silently degrades (the prod
// incident: bin/llama-server shipped 0644).
func TestBundledRuntimeFileMode(t *testing.T) {
	for _, n := range []string{"bin/llama-server", "bin/piper", "bin/llama-server.exe", "bin/sub/tool"} {
		if m := bundledRuntimeFileMode(n); m != 0o755 {
			t.Errorf("%s -> %o, want 0755 (executable)", n, m)
		}
	}
	for _, n := range []string{"lib/libllama.dylib", "model.gguf", "README.md", "share/data.bin"} {
		if m := bundledRuntimeFileMode(n); m != 0o644 {
			t.Errorf("%s -> %o, want 0644", n, m)
		}
	}
}
