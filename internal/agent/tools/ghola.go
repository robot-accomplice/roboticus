package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/proc"
	"roboticus/internal/textutil"
)

const gholaMaxStdoutBytes = 512 * 1024

// GholaTool runs the external `ghola` HTTP client (operator-installed; curl-like)
// to fetch remote pages. Arguments are built explicitly — no shell — and the
// target URL is validated like http_fetch (https only, no private/metadata hosts).
type GholaTool struct {
	// Executable is the ghola binary name or absolute path. Empty means "ghola"
	// resolved via PATH.
	Executable string
}

// NewGholaTool constructs a GholaTool. If exe is empty, "ghola" is used.
func NewGholaTool(exe string) *GholaTool {
	return &GholaTool{Executable: strings.TrimSpace(exe)}
}

func (t *GholaTool) Name() string { return "ghola" }

func (t *GholaTool) Description() string {
	return "Fetch a URL with the external ghola CLI (method, headers, body). " +
		"Redirect following, timeouts, and browser-like profiles are chosen from the request shape (plain GET vs POST/API), not separate fields. Public http(s) only."
}

func (t *GholaTool) Risk() RiskLevel { return RiskCaution }

func (t *GholaTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {"type": "string", "description": "Target URL (https recommended)"},
			"method": {"type": "string", "description": "HTTP method (default GET); passed as ghola -X"},
			"headers": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Optional headers; each passed as ghola -H \"Name: value\""},
			"body": {"type": "string", "description": "Optional body; ghola -d"},
			"timeout_seconds": {"type": "integer", "description": "Hard cap for the subprocess and ghola --timeout in ms (default 30, max 120)"}
		},
		"required": ["url"]
	}`)
}

func (t *GholaTool) resolveExecutable() (string, error) {
	exe := strings.TrimSpace(t.Executable)
	if exe == "" {
		exe = "ghola"
	}
	if filepath.Base(exe) == exe {
		return exec.LookPath(exe)
	}
	return exec.LookPath(exe)
}

// ResolveExecutable returns the concrete ghola executable path that this tool
// will run. Callers use it at registration boundaries so an optional external
// binary is not advertised to the model unless the runtime can execute it.
func (t *GholaTool) ResolveExecutable() (string, error) {
	return t.resolveExecutable()
}

func (t *GholaTool) WithResolvedExecutable(path string) Tool {
	clone := *t
	clone.Executable = strings.TrimSpace(path)
	return &clone
}

func gholaValidateTargetURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("only http and https URLs are supported")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, fmt.Errorf("URL has no host")
	}
	if isPrivateHost(host) {
		return nil, fmt.Errorf("fetching from private or reserved addresses is not allowed")
	}
	return parsed, nil
}

// gholaDeriveClientOpts maps the logical HTTP request to ghola client flags.
// Plain document GETs (no body) get browser-like behavior for sites that reject generic clients;
// POST / non-GET / bodies stay minimal for API-style calls.
func gholaDeriveClientOpts(method, body string) (impersonate string, includeRespHeaders bool) {
	m := strings.TrimSpace(strings.ToUpper(method))
	if m == "" {
		m = "GET"
	}
	if (m == "GET" || m == "HEAD") && strings.TrimSpace(body) == "" {
		return "chrome", true
	}
	return "", false
}

// gholaArgv builds argv for ghola 1.0.0 or later: options first, URL last (see `ghola --help`).
// ghola 1.0.0 reads an option value only in --name=value form, and --timeout is in seconds. The
// body is not in argv: --data=@- reads it from stdin, so its bytes go out as given. --data=@path
// would upload a local file, and a body is model-written.
func gholaArgv(method string, headers map[string]string, hasBody bool, pageURL string, timeoutSec int, impersonate string, includeRespHeaders bool) []string {
	argv := []string{"--follow"}
	if timeoutSec > 0 {
		argv = append(argv, "--timeout="+strconv.Itoa(timeoutSec)+"s")
	}
	if imp := strings.TrimSpace(impersonate); imp != "" {
		argv = append(argv, "--impersonate="+imp)
	}
	if includeRespHeaders {
		argv = append(argv, "--show-headers")
	}
	m := strings.TrimSpace(strings.ToUpper(method))
	if m != "" && m != "GET" {
		argv = append(argv, "--method="+m)
	}
	for k, v := range headers {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		argv = append(argv, fmt.Sprintf("--header=%s: %s", k, strings.TrimSpace(v)))
	}
	if hasBody {
		argv = append(argv, "--data=@-")
	}
	return append(argv, pageURL)
}

// gholaCommand is the ghola process for one request, with the body on stdin.
func gholaCommand(ctx context.Context, bin, method string, headers map[string]string, body, pageURL string, timeoutSec int, impersonate string, includeRespHeaders bool) *exec.Cmd {
	hasBody := strings.TrimSpace(body) != ""
	cmd := exec.CommandContext(ctx, bin, gholaArgv(method, headers, hasBody, pageURL, timeoutSec, impersonate, includeRespHeaders)...)
	if hasBody {
		cmd.Stdin = strings.NewReader(body)
	}
	return cmd
}

func (t *GholaTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var p struct {
		URL            string            `json:"url"`
		Method         string            `json:"method"`
		Headers        map[string]string `json:"headers"`
		Body           string            `json:"body"`
		TimeoutSeconds int               `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(p.URL) == "" {
		return nil, fmt.Errorf("url is required")
	}
	pageURL, err := gholaValidateTargetURL(p.URL)
	if err != nil {
		return nil, err
	}

	timeout := 30
	if p.TimeoutSeconds > 0 {
		timeout = p.TimeoutSeconds
	}
	if timeout < 1 {
		timeout = 1
	}
	if timeout > 120 {
		timeout = 120
	}
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	bin, err := t.resolveExecutable()
	if err != nil {
		return nil, fmt.Errorf("ghola executable: %w", err)
	}

	impersonate, includeHdr := gholaDeriveClientOpts(p.Method, p.Body)

	cmd := gholaCommand(execCtx, bin, p.Method, p.Headers, p.Body, pageURL.String(), timeout, impersonate, includeHdr)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// The turn owns this process group, so anything ghola spawns dies with the turn rather than
	// outliving it: exec.CommandContext cancels only the direct child, and only while it is still
	// running. proc.RunInTurn is the same one call the shared process runner makes, so this path
	// does not get its own rule.
	runErr := proc.RunInTurn(execCtx, cmd)
	// ghola is invoked with --show-headers for GET/HEAD, so its
	// stdout carries the raw HTTP header block. Strip it here — the single
	// web-read sanitizer invariant — so transport headers never reach the model
	// and get templated into a cited answer (ADV-WEB-TRANSPORT-LEAK).
	out := SanitizeWebReadOutput(stdout.String())
	if stderr.Len() > 0 {
		if out != "" {
			out += "\n"
		}
		out += stderr.String()
	}
	if runErr != nil {
		if out == "" {
			out = runErr.Error()
		} else {
			out = runErr.Error() + "\n" + out
		}
	}
	if len(out) > gholaMaxStdoutBytes {
		out = textutil.TruncateBytes(out, gholaMaxStdoutBytes) + "\n...[truncated]"
	}
	outcome := OutcomeForExecError(ctx, execCtx, runErr)
	// ghola exits with curl's codes, and every non-zero code is a failed transfer. Unlike a shell
	// command (grep exits 1 on no match), its output is then no page. Recorded as success, ghola's
	// usage text became a turn's reply (turn 58dbe809, 2026-12-05).
	if runErr != nil && outcome == OutcomeUnknown {
		outcome = OutcomeFailed
	}
	return &Result{Output: out, Source: "builtin", Outcome: outcome}, nil
}
