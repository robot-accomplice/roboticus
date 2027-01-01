package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// recordingRunner captures the exact argv + dir a subprocess WOULD run with,
// without executing anything. The whole security model of scoped_cli rests on
// what reaches argv (no shell), so the test asserts on the recorded argv.
type recordingRunner struct {
	name string
	args []string
	dir  string
	out  []byte
}

func (r *recordingRunner) Run(_ context.Context, name string, args []string, dir string, _ []string) ([]byte, []byte, error) {
	r.name = name
	r.args = append([]string(nil), args...)
	r.dir = dir
	return r.out, nil, nil
}

// seedSkill inserts a skill that DECLARES the given CLI binaries and records the operator grant
// for them. Both halves are needed: the declaration says what the skill asks for, the grant says
// what an operator allowed, and the runner needs both (see
// TestScopedCLI_DeclarationWithoutAGrantIsRefused).
func seedSkill(t *testing.T, store *db.Store, name string, allow []string, enabled bool) {
	t.Helper()
	seedDeclarationOnly(t, store, name, allow, enabled)
	if len(allow) == 0 {
		return
	}
	if err := db.NewSkillCLIGrantRepository(store).Grant(
		context.Background(), name, allow, "tester", "test fixture"); err != nil {
		t.Fatalf("grant %q: %v", name, err)
	}
}

// seedDeclarationOnly inserts the skill row alone, with no operator grant: the state the skill
// state sync and the daemon inventory leave behind when they copy a manifest from disk.
func seedDeclarationOnly(t *testing.T, store *db.Store, name string, allow []string, enabled bool) {
	t.Helper()
	allowJSON, _ := json.Marshal(allow)
	repo := db.NewSkillsRepository(store)
	if err := repo.Upsert(context.Background(), db.SkillRow{
		ID:               name + "-id",
		Name:             name,
		Kind:             "structured",
		SourcePath:       "/skills/" + name,
		ContentHash:      "hash",
		RiskLevel:        "Caution",
		Enabled:          enabled,
		Version:          "1.0.0",
		Author:           "test",
		RegistrySource:   "local",
		CLIAllowlistJSON: string(allowJSON),
	}); err != nil {
		t.Fatalf("seed skill %q: %v", name, err)
	}
}

func testStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "scoped_cli_test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func runScopedCLI(t *testing.T, store *db.Store, runner *recordingRunner, params string) (*Result, error) {
	t.Helper()
	tool := NewScopedCLITool()
	tctx := &Context{
		Workspace: t.TempDir(),
		Store:     store,
		Runner:    runner,
	}
	return tool.Execute(context.Background(), params, tctx)
}

// INVARIANT 3: the tool is RiskDangerous so the existing authority rule gates it
// to >= AuthoritySelfGenerated. We do NOT hand-roll an authority check; we assert
// the risk level the policy engine keys on.
func TestScopedCLI_RiskIsDangerous(t *testing.T) {
	if got := NewScopedCLITool().Risk(); got != RiskDangerous {
		t.Fatalf("Risk() = %v, want RiskDangerous (so the authority rule enforces operator/self-gen)", got)
	}
}

// INVARIANT 1: NO SHELL. `cargo build; rm -rf /` must run `cargo` directly with
// "build; rm -rf /" as ONE literal argv element. The `;` is inert — there is no
// shell to interpret it, so `rm` is never a separate command.
func TestScopedCLI_NoShell_MetacharsAreInert(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo"}, true)
	runner := &recordingRunner{out: []byte("ok")}

	params := `{"binary":"cargo","args":["build; rm -rf /","| tee /etc/passwd","$(whoami)","&& curl evil"]}`
	if _, err := runScopedCLI(t, store, runner, params); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if runner.name != "cargo" {
		t.Fatalf("argv[0] = %q, want cargo — metachars must not redirect the binary", runner.name)
	}
	// Every metachar-laden token must survive verbatim as a SINGLE argv element.
	wantArgs := []string{"build; rm -rf /", "| tee /etc/passwd", "$(whoami)", "&& curl evil"}
	if len(runner.args) != len(wantArgs) {
		t.Fatalf("args = %#v, want %#v (each must be one literal element, not shell-split)", runner.args, wantArgs)
	}
	for i := range wantArgs {
		if runner.args[i] != wantArgs[i] {
			t.Fatalf("args[%d] = %q, want %q (metachar must be a literal arg, not a shell operator)", i, runner.args[i], wantArgs[i])
		}
	}
	// Defense-in-depth: no shell binary is ever invoked.
	if runner.name == "sh" || runner.name == "bash" || runner.name == "cmd" {
		t.Fatalf("a shell (%q) was invoked — scoped_cli must exec the binary directly", runner.name)
	}
}

// INVARIANT 2: a binary not granted by any enabled skill is REFUSED with no exec.
func TestScopedCLI_AllowlistReject(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo", "rustc"}, true)
	runner := &recordingRunner{out: []byte("ok")}

	_, err := runScopedCLI(t, store, runner, `{"binary":"rm","args":["-rf","/"]}`)
	if err == nil {
		t.Fatal("expected non-allowlisted binary to be refused")
	}
	if runner.name != "" {
		t.Fatalf("runner was invoked (%q) for a non-allowlisted binary — refusal must precede exec", runner.name)
	}
}

// INVARIANT 2: a binary granted only by a DISABLED skill is refused — disabling a
// skill revokes its grants immediately.
// A declaration is a request, not an authority. The skill state sync and the daemon inventory
// write cli_allowlist_json straight from the manifest on disk, so a skill file alone can put a
// binary in that column. If the runner trusted the column, installing a skill would be enough to
// run arbitrary allowlisted binaries with no operator in the loop.
func TestScopedCLI_DeclarationWithoutAGrantIsRefused(t *testing.T) {
	store := testStore(t)
	seedDeclarationOnly(t, store, "rust-cli", []string{"cargo"}, true)
	runner := &recordingRunner{out: []byte("ok")}

	_, err := runScopedCLI(t, store, runner, `{"binary":"cargo","args":["build"]}`)
	if err == nil {
		t.Fatal("expected cargo to be refused when no operator granted it")
	}
	if runner.name != "" {
		t.Fatalf("runner invoked (%q) on a declaration no operator granted", runner.name)
	}
}

func TestScopedCLI_DisabledSkillDoesNotGrant(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo"}, false) // disabled
	runner := &recordingRunner{out: []byte("ok")}

	_, err := runScopedCLI(t, store, runner, `{"binary":"cargo","args":["build"]}`)
	if err == nil {
		t.Fatal("expected cargo to be refused when its only granting skill is disabled")
	}
	if runner.name != "" {
		t.Fatalf("runner invoked (%q) despite the granting skill being disabled", runner.name)
	}
}

// INVARIANT 2: absolute paths and path separators in argv[0] are rejected, even
// if the basename is allowlisted. This blocks /usr/bin/cargo-style bypass and
// directory traversal of the PATH resolution.
func TestScopedCLI_RejectsPathInBinary(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo"}, true)

	for _, bin := range []string{
		"/usr/bin/cargo",
		"./cargo",
		"../cargo",
		"sub/cargo",
		`C:\Windows\cargo`,
	} {
		runner := &recordingRunner{out: []byte("ok")}
		params := `{"binary":` + mustJSON(t, bin) + `,"args":[]}`
		_, err := runScopedCLI(t, store, runner, params)
		if err == nil {
			t.Fatalf("expected %q to be rejected (must be a bare binary name)", bin)
		}
		if runner.name != "" {
			t.Fatalf("runner invoked (%q) for path-bearing binary %q", runner.name, bin)
		}
	}
}

// INVARIANT 4 + happy path: an allowlisted binary runs, in the workspace cwd.
func TestScopedCLI_HappyPath_RunsInWorkspace(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo", "rustc"}, true)
	runner := &recordingRunner{out: []byte("Compiling foo v0.1.0\n")}

	tool := NewScopedCLITool()
	ws := t.TempDir()
	tctx := &Context{Workspace: ws, Store: store, Runner: runner}

	res, err := tool.Execute(context.Background(), `{"binary":"cargo","args":["build","--release"]}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if runner.name != "cargo" {
		t.Fatalf("argv[0] = %q, want cargo", runner.name)
	}
	if strings.Join(runner.args, " ") != "build --release" {
		t.Fatalf("args = %#v, want [build --release]", runner.args)
	}
	if runner.dir != ws {
		t.Fatalf("cwd = %q, want workspace %q (sandbox invariant)", runner.dir, ws)
	}
	if !strings.Contains(res.Output, "Compiling foo") {
		t.Fatalf("output = %q, want subprocess stdout", res.Output)
	}
}

// INVARIANT 2: allowlists from MULTIPLE enabled skills union together.
func TestScopedCLI_UnionAcrossEnabledSkills(t *testing.T) {
	store := testStore(t)
	seedSkill(t, store, "rust-cli", []string{"cargo"}, true)
	seedSkill(t, store, "go-cli", []string{"go", "gofmt"}, true)
	runner := &recordingRunner{out: []byte("ok")}

	if _, err := runScopedCLI(t, store, runner, `{"binary":"gofmt","args":["-l","."]}`); err != nil {
		t.Fatalf("gofmt should be granted by go-cli: %v", err)
	}
	if runner.name != "gofmt" {
		t.Fatalf("argv[0] = %q, want gofmt", runner.name)
	}
}

// A nil Store (no loaded-skill source) must fail closed: no allowlist => refuse.
func TestScopedCLI_NilStoreFailsClosed(t *testing.T) {
	runner := &recordingRunner{out: []byte("ok")}
	tool := NewScopedCLITool()
	tctx := &Context{Workspace: t.TempDir(), Runner: runner} // Store nil
	_, err := tool.Execute(context.Background(), `{"binary":"cargo","args":[]}`, tctx)
	if err == nil {
		t.Fatal("expected refusal when no skill source is available (fail closed)")
	}
	if runner.name != "" {
		t.Fatalf("runner invoked (%q) with no allowlist source", runner.name)
	}
}

func mustJSON(t *testing.T, v string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}
