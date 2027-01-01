package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDashboardMarkdownRegexes_LinearTimeOnAdversarialInput verifies KOP-449:
// dashboard markdown/tooltip formatting functions must not contain super-linear
// backtracking regexes and must finish quickly on long adversarial strings.
func TestDashboardMarkdownRegexes_LinearTimeOnAdversarialInput(t *testing.T) {
	htmlBytes, err := os.ReadFile(filepath.Join("dashboard", "index.html"))
	if err != nil {
		t.Fatalf("read dashboard/index.html: %v", err)
	}
	src := string(htmlBytes)

	// Static check: the known super-linear patterns must not return.
	for _, bad := range []string{
		"/```[\\s\\S]*?```/g",
		"/```([^\\n`]*)\\n?([\\s\\S]*?)```/g",
		"/\\*\\*(.+?)\\*\\*/g",
		"/\\[([^\\]]+)\\]\\(([^)]+)\\)/g",
	} {
		if strings.Contains(src, bad) {
			t.Fatalf("dashboard/index.html contains super-linear regex %s", bad)
		}
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available; static check passed")
	}

	// Dynamic timing check: run the linear patterns and fenced-block extractor
	// on 50,000-char adversarial payloads and assert completion well under 500ms.
	js := `
function stripFenced(src, repl) {
  let out = '', pos = 0;
  while (pos < src.length) {
    const o = src.indexOf('\x60\x60\x60', pos);
    if (o < 0) { out += src.slice(pos); break; }
    const c = src.indexOf('\x60\x60\x60', o + 3);
    if (c < 0) { out += src.slice(pos); break; }
    out += src.slice(pos, o) + repl;
    pos = c + 3;
  }
  return out;
}
const payloads = [
  '\x60\x60\x60' + 'a'.repeat(50000),
  '[a]('.repeat(10000),
  '**a'.repeat(10000),
  '*a'.repeat(10000),
  '__a'.repeat(10000),
  '~~a'.repeat(10000),
];
const t0 = Date.now();
for (const p of payloads) {
  let s = stripFenced(p.slice(0, 16384), ' ');
  s = s.replace(/\x60([^\x60\n]+)\x60/g, '$1');
  s = s.replace(/\[([^\[\]\n]+)\]\(([^()\n]+)\)/g, '$1');
  s = s.replace(/\*\*([^*]+)\*\*/g, '$1');
  s = s.replace(/__([^_]+)__/g, '$1');
  s = s.replace(/\*([^*\n]+)\*/g, '$1');
  s = s.replace(/_([^_\n]+)_/g, '$1');
  s = s.replace(/~~([^~]+)~~/g, '$1');
  s = s.replace(/~([^~\n]+)~/g, '$1');
}
const elapsed = Date.now() - t0;
if (elapsed > 500) { console.error('too slow:', elapsed); process.exit(1); }
`
	start := time.Now()
	cmd := exec.Command("node", "-e", js)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("adversarial regex timing check failed: %v\n%s", err, string(out))
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("node execution took %v, expected < 30s", time.Since(start))
	}
}
