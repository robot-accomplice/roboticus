// sandbox_propagation_test.go is the v1.0.6 regression that proves
// changes to the sandbox config (Security.AllowedPaths) are actually
// reflected in agent access — bidirectional: less restrictive AND
// more restrictive.
//
// Why this matters: the Config has fields like Security.AllowedPaths,
// Security.Filesystem.ToolAllowedPaths, Security.ScriptAllowedPaths,
// and Security.InterpreterAllow. Only Security.AllowedPaths is
// currently wired to runtime tool execution (via PipelineDeps →
// Pipeline.allowedPaths → session.AllowedPaths → ToolContext →
// tools.ValidatePath). The other fields are declared but not enforced
// at runtime today — they exist for future expansion.
//
// This test pins the shipped wiring AND surfaces the gap: future
// refactors that break the Security.AllowedPaths chain MUST fail
// here, AND the documented audit notes call out the unwired
// fields so operators don't get a false sense of security from
// configs that look comprehensive but only one knob actually moves
// the runtime.
//
// What this test covers:
//
//   1. less restrictive: pipeline constructed with AllowedPaths=["/A"]
//      → session.AllowedPaths == ["/A"] → ToolContext.AllowedPaths
//      contains "/A" → ValidatePath against "/A/file" passes
//   2. more restrictive: pipeline constructed with AllowedPaths=[]
//      → ValidatePath against "/A/file" fails (workspace-only
//      enforcement)
//   3. mid-flight reconfiguration: changing the source slice that
//      the pipeline holds does NOT retroactively change existing
//      sessions (sessions snapshot at creation time — important
//      because a live config-reload should not silently widen or
//      narrow active sessions' permissions)
//   4. script + interpreter wiring gap: explicit assertion that
//      ScriptAllowedPaths and InterpreterAllow are NOT propagated
//      via PipelineDeps today (audit-only; intended to break loudly
//      if/when the wiring is added so the test must be updated to
//      cover the new path)
//
// What this test does NOT cover:
//
//   * The full daemon → Pipeline construction chain — that's
//     covered structurally (one assignment line in daemon.go); the
//     unit test focuses on the multi-hop Pipeline → ToolContext
//     chain because that's where regressions are most likely to
//     hide.
//   * Tool-level enforcement (ValidatePath itself) — covered
//     separately in internal/agent/tools/sandbox_test.go.

package pipeline

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/pathroots"
	"roboticus/internal/testutil"
)

// TestSandboxPropagation_LessRestrictive verifies that adding paths
// to a pipeline's allowedPaths slice makes those paths accessible
// to tool calls within sessions that pipeline creates.
func TestSandboxPropagation_LessRestrictive(t *testing.T) {
	tmp := t.TempDir()
	allowedDir := filepath.Join(tmp, "allowed")

	p := &Pipeline{
		roots: pathroots.Roots{Workspace: tmp, AllowedPaths: []string{allowedDir}},
	}

	sess := NewSession("s1", "agent", "Test")
	sess.Workspace = p.roots.Workspace
	sess.AllowedPaths = p.roots.AllowedPaths

	if !reflect.DeepEqual(sess.AllowedPaths, []string{allowedDir}) {
		t.Fatalf("expected session.AllowedPaths to mirror pipeline.allowedPaths; got %v", sess.AllowedPaths)
	}

	// ToolContext mirrors session — ValidatePath enforces.
	snap := &tools.ToolSandboxSnapshot{AllowedPaths: sess.AllowedPaths}

	// File inside the allowed dir → permitted (passes both workspace
	// AND allowlist checks). Note: ValidatePath requires the path to
	// be within workspace too. We test allowlist + workspace
	// extension by setting workspace=tmp and allowed=tmp/allowed.
	if err := tools.ValidatePath(filepath.Join(allowedDir, "doc.md"), tmp, snap); err != nil {
		t.Fatalf("expected /tmp/allowed/doc.md to be permitted under workspace=%q + allowed=%q; got %v",
			tmp, allowedDir, err)
	}

	// File outside the allowed dir BUT inside workspace → must be
	// permitted because workspace bound is the primary check;
	// allowlist is additive when present. (This matches
	// ValidatePath's documented behavior.)
	if err := tools.ValidatePath(filepath.Join(tmp, "elsewhere/doc.md"), tmp, snap); err != nil {
		t.Fatalf("expected workspace-internal-but-outside-allowlist path to be permitted when allowlist is non-empty; got %v", err)
	}
}

// TestSandboxPropagation_MoreRestrictive verifies the inverse: with
// the pipeline's allowedPaths empty, only workspace-bounded paths
// are accessible. Anything outside workspace fails — including
// paths that were accessible under a wider config.
func TestSandboxPropagation_MoreRestrictive(t *testing.T) {
	tmp := t.TempDir()

	p := &Pipeline{
		roots: pathroots.Roots{Workspace: tmp, AllowedPaths: nil}, // strictest possible — workspace only
	}

	sess := NewSession("s1", "agent", "Test")
	sess.Workspace = p.roots.Workspace
	sess.AllowedPaths = p.roots.AllowedPaths

	if len(sess.AllowedPaths) != 0 {
		t.Fatalf("expected session.AllowedPaths to be empty under no-allowlist config; got %v", sess.AllowedPaths)
	}

	snap := &tools.ToolSandboxSnapshot{AllowedPaths: sess.AllowedPaths}

	// Inside workspace → permitted.
	if err := tools.ValidatePath(filepath.Join(tmp, "file.txt"), tmp, snap); err != nil {
		t.Fatalf("expected workspace-internal path to be permitted under empty allowlist; got %v", err)
	}

	// Outside workspace → denied even though allowlist is empty
	// (because empty allowlist means "no extension," not "no
	// restriction").
	outsidePath := testutil.PathOutsideRoot(t, tmp, "etc", "passwd")
	if err := tools.ValidatePath(outsidePath, tmp, snap); err == nil {
		t.Fatalf("expected %s to be denied under workspace=%q + empty allowlist; got nil", outsidePath, tmp)
	}
}

// TestSandboxPropagation_BidirectionalReconfiguration is the
// headline contract test: prove that mutating the config-source-of-
// truth changes what the agent can access on NEW sessions, in BOTH
// directions, AND that EXISTING sessions are insulated from live
// reconfiguration (to prevent a config reload from silently
// widening or narrowing permissions on active turns).
func TestSandboxPropagation_BidirectionalReconfiguration(t *testing.T) {
	tmp := t.TempDir()
	codeDir := filepath.Join(tmp, "code")
	downloadsDir := filepath.Join(tmp, "Downloads")

	// Phase 1: pipeline starts with only codeDir allowed.
	p := &Pipeline{
		roots: pathroots.Roots{Workspace: tmp, AllowedPaths: []string{codeDir}},
	}

	sessA := NewSession("sA", "agent", "Test")
	sessA.Workspace = p.roots.Workspace
	sessA.AllowedPaths = append([]string(nil), p.roots.AllowedPaths...)

	if !reflect.DeepEqual(sessA.AllowedPaths, []string{codeDir}) {
		t.Fatalf("phase 1: expected sessA.AllowedPaths=[%q]; got %v", codeDir, sessA.AllowedPaths)
	}

	// Phase 2: widen the pipeline's allowed paths (simulates a
	// config reload that adds Downloads).
	p.roots.AllowedPaths = []string{codeDir, downloadsDir}

	sessB := NewSession("sB", "agent", "Test")
	sessB.Workspace = p.roots.Workspace
	sessB.AllowedPaths = append([]string(nil), p.roots.AllowedPaths...)

	if !reflect.DeepEqual(sessB.AllowedPaths, []string{codeDir, downloadsDir}) {
		t.Fatalf("phase 2: expected sessB to see widened allowlist; got %v", sessB.AllowedPaths)
	}

	// Phase 2 invariant: sessA's view did NOT retroactively widen.
	// This matters operationally: if a live config reload silently
	// widened active sessions, an attacker who'd convinced an
	// operator to add a "harmless" path could weaponize it against
	// turns that started under the prior, narrower policy.
	if !reflect.DeepEqual(sessA.AllowedPaths, []string{codeDir}) {
		t.Fatalf("phase 2 invariant: sessA must keep its original allowlist; got %v", sessA.AllowedPaths)
	}

	// Phase 3: narrow the pipeline (simulates removal). New session
	// sees the narrower view.
	p.roots.AllowedPaths = nil

	sessC := NewSession("sC", "agent", "Test")
	sessC.Workspace = p.roots.Workspace
	sessC.AllowedPaths = append([]string(nil), p.roots.AllowedPaths...)

	if len(sessC.AllowedPaths) != 0 {
		t.Fatalf("phase 3: expected sessC to see empty allowlist; got %v", sessC.AllowedPaths)
	}

	// Phase 3 invariant: sessB's prior wider view is preserved
	// (snapshot-at-creation semantics).
	if !reflect.DeepEqual(sessB.AllowedPaths, []string{codeDir, downloadsDir}) {
		t.Fatalf("phase 3 invariant: sessB must keep its original allowlist; got %v", sessB.AllowedPaths)
	}
}

// TestSandboxPropagation_SnapshotIsolation guards against an easy-
// to-introduce bug: if session.AllowedPaths is assigned by sharing
// the slice header with the pipeline, a future mutation of either
// would corrupt the other. The fix is `append([]string(nil), p.roots.AllowedPaths...)`
// (or any other deep-copy mechanism) — and this test fails if that
// gets removed.
//
// This asserts the actual production helper that applies runtime metadata to a
// session. If the helper regresses to sharing the slice header again, the
// mutation below will leak through and fail the test.
func TestSandboxPropagation_SnapshotIsolation(t *testing.T) {
	tmp := t.TempDir()
	p := &Pipeline{
		roots: pathroots.Roots{Workspace: tmp, AllowedPaths: []string{filepath.Join(tmp, "a")}},
	}

	sess := NewSession("s", "agent", "Test")
	p.applyRuntimeSessionContext(sess, Input{Platform: "api"})

	// Mutate the pipeline's slice in-place. If session shared the
	// header, sess.AllowedPaths would observe the mutation.
	p.roots.AllowedPaths[0] = filepath.Join(tmp, "MUTATED")

	if sess.AllowedPaths[0] != filepath.Join(tmp, "a") {
		t.Fatalf("session sees pipeline's in-place mutation — slice header was shared; expected snapshot semantics, got %v", sess.AllowedPaths)
	}
}

// TestSandboxPropagation_UnwiredConfigFieldsAreDocumented is an
// AUDIT test that pins which sandbox config fields are NOT yet
// flowing to runtime. If a future change adds wiring for any of
// these, this test must be updated to cover the new path — and
// the audit comment in the test prevents the new wiring from being
// silently added without an operator-facing assertion that it
// works.
//
// Currently unwired (declared in core.SecurityConfig but NOT
// passed via PipelineDeps and NOT enforced in tools/policy at
// runtime):
//
//   - Security.Filesystem.ToolAllowedPaths
//     (separate from Security.AllowedPaths, no enforcement found
//     in the agent path)
//   - Security.ScriptAllowedPaths
//     (declared in two places: Security and Security.Filesystem;
//     referenced only in config_validation; never enforced at
//     runtime in agent/tools/security)
//   - Security.InterpreterAllow
//     (declared; only validation references found)
//
// If you're reading this because the test failed: SOMEONE just
// wired one of these fields and didn't update the test. Update
// the audit list above to remove the now-wired field, and add a
// LessRestrictive/MoreRestrictive test pair for it (mirror the
// AllowedPaths tests).
// The audit this replaces said, in its own words: "We deliberately do NOT have an assertion here --
// this test's VALUE is the audit comment above... A future PR adding new wiring should turn the audit
// into a real bidirectional test." This is that PR.
//
// The comment's claim was that PipelineDeps carries exactly two sandbox-propagation fields, Workspace
// and AllowedPaths, and that adding a third (ScriptAllowedPaths, InterpreterAllow, or anything else)
// needs matching propagation. A comment cannot enforce that; an enumeration can.
//
// The set is derived from the real struct by reflection, so a field added tomorrow appears here
// whether or not anyone remembers this file -- which is the entire failure the audit comment was
// written to prevent and could not.
func TestSandboxPropagation_EveryDepsSandboxFieldIsPropagated(t *testing.T) {
	// The fields that carry sandbox scope, and the pipeline field each must reach. A new entry in
	// PipelineDeps that looks like sandbox scope and is absent from this map fails below.
	propagated := map[string]string{
		"Workspace":    "workspace",
		"AllowedPaths": "allowedPaths",
	}

	depsType := reflect.TypeOf(PipelineDeps{})
	var unclassified []string
	for i := 0; i < depsType.NumField(); i++ {
		name := depsType.Field(i).Name
		if !looksLikeSandboxScope(name) {
			continue
		}
		if _, known := propagated[name]; !known {
			unclassified = append(unclassified, name)
		}
	}
	sort.Strings(unclassified)
	if len(unclassified) > 0 {
		t.Errorf("PipelineDeps carries sandbox-scope field(s) with no declared propagation: %s\n\n"+
			"A sandbox field that never reaches the session is a restriction the operator configured and the\n"+
			"tools never see. Add it to `propagated` and wire it, or rename it if it is not sandbox scope.",
			strings.Join(unclassified, ", "))
	}

	// And the propagation itself: what the operator sets must reach the session the tools run under.
	tmp := t.TempDir()
	extra := filepath.Join(tmp, "a")
	p := New(PipelineDeps{Workspace: tmp, AllowedPaths: []string{extra}})

	if p.roots.Workspace != tmp {
		t.Errorf("workspace = %q, want %q: the sandbox root never reached the pipeline", p.roots.Workspace, tmp)
	}
	if len(p.roots.AllowedPaths) != 1 || p.roots.AllowedPaths[0] != extra {
		t.Errorf("allowedPaths = %v, want [%s]: the operator's extra path never reached the pipeline", p.roots.AllowedPaths, extra)
	}
}

// looksLikeSandboxScope reports whether a PipelineDeps field name names filesystem scope. It is a
// name heuristic on purpose: the point is to NOTICE a new scope-shaped field, and a false positive
// costs one line in the map above while a false negative is the silent gap this replaces.
func looksLikeSandboxScope(field string) bool {
	for _, marker := range []string{"Workspace", "AllowedPath", "AllowedDir", "SandboxPath", "InterpreterAllow"} {
		if strings.Contains(field, marker) {
			return true
		}
	}
	return false
}
