package tools

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// On 2026-12-05 (turns 56444e1c, 58dbe809) every ghola call exited 2 and printed ghola's usage text.
// ghola 1.0.0 dropped the v0 flags Roboticus sent (-L, -X, -i, --timeout in milliseconds), and it reads
// an option value only in --name=value form. The argv unit tests pinned the v0 strings, so they
// passed while every real call failed. This test runs the installed binary against a local server.
func gholaForContract(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("ghola")
	if err != nil {
		t.Skip("ghola is not installed; the contract test needs the real binary")
	}
	return bin
}

type gholaSeen struct {
	method, accept, body string
}

func gholaContractServer(t *testing.T, seen *gholaSeen) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/page", http.StatusFound)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = gholaSeen{method: r.Method, accept: r.Header.Get("Accept"), body: string(b)}
		_, _ = w.Write([]byte("PAGE-BODY"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runGholaContract(t *testing.T, method string, headers map[string]string, body, target string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	impersonate, includeHdr := gholaDeriveClientOpts(method, body)
	cmd := gholaCommand(ctx, gholaForContract(t), method, headers, body, target, 10, impersonate, includeHdr)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("ghola %v: %v\n%s", cmd.Args[1:], err, stderr.String())
	}
	return SanitizeWebReadOutput(stdout.String())
}

func TestGholaContract_DocumentGETFollowsRedirect(t *testing.T) {
	var seen gholaSeen
	srv := gholaContractServer(t, &seen)
	out := runGholaContract(t, "", map[string]string{"Accept": "text/html"}, "", srv.URL+"/start")
	if strings.TrimSpace(out) != "PAGE-BODY" {
		t.Fatalf("output = %q, want the page body alone", out)
	}
	if seen.method != http.MethodGet || seen.accept != "text/html" {
		t.Fatalf("server saw %+v", seen)
	}
}

// A body that starts with "@" is data, not a file name: ghola's --data=@path uploads a local file.
func TestGholaContract_PostSendsBodyBytesAsGiven(t *testing.T) {
	var seen gholaSeen
	srv := gholaContractServer(t, &seen)
	runGholaContract(t, "POST", map[string]string{"Content-Type": "text/plain"}, "@/etc/hosts", srv.URL+"/page")
	if seen.method != http.MethodPost || seen.body != "@/etc/hosts" {
		t.Fatalf("server saw %+v, want POST with the literal body @/etc/hosts", seen)
	}
}

// On 2026-12-05 (turn 58dbe809) ghola exited 2 and printed its usage text, the call was recorded as
// success, and the deadline fallback sent that usage text three times as the reply. ghola exits with
// curl's codes, so a non-zero exit is a failed transfer, not a page.
func TestGholaTool_NonZeroExitIsAFailedFetch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a /bin/sh script, which Windows cannot run")
	}
	orig := privateHostResolver
	privateHostResolver = &sequenceResolver{answers: [][]net.IPAddr{{{IP: net.ParseIP("93.184.216.34")}}}}
	defer func() { privateHostResolver = orig }()

	stand := filepath.Join(t.TempDir(), "ghola-standin")
	script := "#!/bin/sh\necho 'ghola 1.0.0' >&2\necho 'Usage: ghola [options] URL...' >&2\nexit 2\n"
	if err := os.WriteFile(stand, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := NewGholaTool(stand).Execute(context.Background(), `{"url":"https://example.com/"}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.Outcome != OutcomeFailed {
		t.Fatalf("outcome = %v, want OutcomeFailed; output %q", result.Outcome, result.Output)
	}
}
