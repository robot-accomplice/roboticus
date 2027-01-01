package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/textutil"
)

// scopedCLIMaxOutputBytes caps captured stdout+stderr so a chatty build can't
// balloon the turn. Matches the bounded-output discipline of ghola.
const scopedCLIMaxOutputBytes = 256 * 1024

// scopedCLIDefaultTimeoutSeconds / Max bound the subprocess lifetime.
const (
	scopedCLIDefaultTimeoutSeconds = 60
	scopedCLIMaxTimeoutSeconds     = 600
)

// ScopedCLITool runs a SPECIFIC, allowlisted CLI binary (e.g. cargo, rustc)
// directly — without a shell — so a CLI-tool skill can drive its toolchain
// without being granted full `bash`.
//
// Security model (F19):
//   - NO SHELL. The binary is executed via the ProcessRunner seam, which calls
//     exec.CommandContext(binary, args...). There is no `sh -c`, so shell
//     metacharacters (|, ;, &, $, `, >, <, newline) are inert literal argv, not
//     operators. `cargo build; rm -rf /` runs cargo with one literal arg.
//   - ALLOWLIST. argv[0] must be a BARE binary name present in the union of the
//     currently-ENABLED skills' cli_allowlist. A name with a path separator or
//     an absolute path is refused (no /usr/bin/x bypass; PATH resolution only).
//   - AUTHORITY. Risk() == RiskDangerous, so the existing policy authority rule
//     gates this tool to >= AuthoritySelfGenerated. No authority check is
//     hand-rolled here.
//   - SANDBOX. cwd is the workspace; the subprocess is bounded by a context
//     timeout and the captured output is capped.
type ScopedCLITool struct{}

// NewScopedCLITool constructs the scoped CLI runner.
func NewScopedCLITool() *ScopedCLITool { return &ScopedCLITool{} }

func (t *ScopedCLITool) Name() string { return "scoped_cli" }

func (t *ScopedCLITool) Description() string {
	return "Run a specific allowlisted CLI binary (e.g. cargo, rustc) directly in the workspace, " +
		"without a shell. The binary must be granted by an enabled skill's cli_allowlist; arguments are " +
		"passed verbatim as argv (shell metacharacters are inert). Use this instead of bash for scoped toolchains."
}

// Risk reports RiskDangerous: executing a binary is code execution, and the
// authority rule gates RiskDangerous to self-generated-or-higher authority. This
// is the SYSTEMIC gate — do not add a parallel authority check.
func (t *ScopedCLITool) Risk() RiskLevel { return RiskDangerous }

func (t *ScopedCLITool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"binary": {"type": "string", "description": "Bare binary name to run (e.g. cargo). Must be granted by an enabled skill's cli_allowlist. No paths."},
			"args": {"type": "array", "items": {"type": "string"}, "description": "Arguments passed verbatim as argv (no shell interpretation)."},
			"timeout_seconds": {"type": "integer", "description": "Hard cap on the subprocess (default 60, max 600)."}
		},
		"required": ["binary"]
	}`)
}

func (t *ScopedCLITool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Binary         string   `json:"binary"`
		Args           []string `json:"args"`
		TimeoutSeconds int      `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}

	binary := strings.TrimSpace(p.Binary)
	if binary == "" {
		return nil, fmt.Errorf("binary is required")
	}
	// INVARIANT 2 (path reject): argv[0] must be a bare name. A path separator or
	// absolute path would let an allowlisted basename smuggle a different binary
	// (e.g. /tmp/cargo) past PATH resolution, so reject before any lookup.
	if err := rejectNonBareBinary(binary); err != nil {
		return nil, err
	}

	// INVARIANT 2 (allowlist): argv[0] must be granted by an enabled skill. Fail
	// closed when there is no skill source to consult.
	if tctx == nil || tctx.Store == nil {
		return nil, fmt.Errorf("scoped_cli: no skill source available to authorize %q", binary)
	}
	allow, err := db.NewSkillsRepository(tctx.Store).EnabledCLIAllowlist(ctx)
	if err != nil {
		return nil, fmt.Errorf("scoped_cli: resolving allowlist: %w", err)
	}
	if _, ok := allow[binary]; !ok {
		// Two different causes read the same here, so name both: no enabled skill
		// declares the binary, or one declares it and no operator granted it.
		return nil, fmt.Errorf(
			"scoped_cli: %q is not granted. An enabled skill must declare it in cli_allowlist, "+
				"and an operator must run `roboticus skills grant-cli <SKILL> %s`", binary, binary)
	}

	timeout := scopedCLIDefaultTimeoutSeconds
	if p.TimeoutSeconds > 0 {
		timeout = p.TimeoutSeconds
	}
	if timeout > scopedCLIMaxTimeoutSeconds {
		timeout = scopedCLIMaxTimeoutSeconds
	}
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	// INVARIANT 1 (no shell) + INVARIANT 4 (sandbox cwd): the binary is run
	// DIRECTLY via the runner (exec.CommandContext), in the workspace. Args reach
	// argv verbatim — metacharacters are literal, not shell operators.
	stdout, stderr, runErr := tctx.GetRunner().Run(execCtx, binary, p.Args, tctx.Workspace, nil)

	out := string(stdout)
	if len(stderr) > 0 {
		if out != "" {
			out += "\n"
		}
		out += string(stderr)
	}
	if runErr != nil {
		msg := fmt.Sprintf("error: %v", runErr)
		if out == "" {
			out = msg
		} else {
			out = msg + "\n" + out
		}
	}
	if len(out) > scopedCLIMaxOutputBytes {
		out = textutil.TruncateBytes(out, scopedCLIMaxOutputBytes) + "\n...[truncated]"
	}
	return &Result{Output: out, Source: "builtin", Outcome: OutcomeForExecError(ctx, ctx, runErr)}, nil
}

// rejectNonBareBinary fails closed unless name is a bare binary name: no path
// separators (forward or back slash), no leading/trailing dots that imply a
// relative path. PATH resolution then chooses the executable.
func rejectNonBareBinary(name string) error {
	// Single source of truth (core.IsBareBinaryName): rejects path separators,
	// embedded/surrounding whitespace, "."/".." and empty — so the requested
	// binary can never smuggle a path past the allowlist or carry a whitespace
	// name that mismatches confusingly.
	if !core.IsBareBinaryName(name) {
		return fmt.Errorf("scoped_cli: binary %q must be a bare executable name (no path, no whitespace)", name)
	}
	return nil
}
