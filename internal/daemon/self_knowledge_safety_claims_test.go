package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// docs/architext/data is not prose in a README. It is the substrate the agent READS to answer
// questions about itself, so a claim there is an answer the operator will be given.
//
// The claim that shipped (KOP-108 (#342)) was: "browser_evaluate is default-gated as RCE-equivalent whenever
// the browser runtime is enabled", stated unconditionally in four files. The code does add
// browser_evaluate to the gated set whenever the browser is enabled -- but gating only BLOCKS under
// approvals.enabled=true. The source comment says so in as many words: "This does NOT enable
// approvals: with approvals disabled the gate is a no-op." So an operator asking "is browser_evaluate
// gated?" was told an unconditional yes while an RCE-equivalent tool ran like any other.
//
// A document that overstates a safety property on an RCE-equivalent surface is a safety defect, not
// a documentation defect, and the reason it survived is that nothing checked the claim against the
// code. This does.
func architextClaims(t *testing.T) map[string][]string {
	t.Helper()
	dir := filepath.Join(repoRootFor(t), "docs", "architext", "data")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("architext data not present: %v", err)
	}
	out := map[string][]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		var doc any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatalf("%s is not valid JSON: %v", e.Name(), err)
		}
		out[e.Name()] = collectStrings(doc, nil)
	}
	if len(out) == 0 {
		t.Fatal("no architext data files found; this gate would pass vacuously")
	}
	return out
}

// collectStrings walks the document and returns every string LEAF.
//
// The unit has to be the string value, not a line or a full-stop-delimited fragment: one architext
// string is one claim a reader is shown. An earlier draft of this gate split on ". " and reported
// false offenders by joining text across unrelated JSON fields -- the check has to know the shape of
// what it is reading, or it reports on artifacts of its own parsing.
func collectStrings(v any, acc []string) []string {
	switch t := v.(type) {
	case string:
		return append(acc, t)
	case []any:
		for _, e := range t {
			acc = collectStrings(e, acc)
		}
	case map[string]any:
		for _, e := range t {
			acc = collectStrings(e, acc)
		}
	}
	return acc
}

func repoRootFor(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// THE GATE. Any self-knowledge sentence that claims a tool is gated must also carry the precondition
// that makes gating real. Without it the sentence is not merely incomplete: it is false on the
// configuration where it matters most.
//
// The check is per-SENTENCE rather than per-file on purpose. A file that mentions
// "approvals.enabled" somewhere else entirely would satisfy a whole-file check while the sentence an
// operator actually gets back still overstates the guarantee.
func TestSelfKnowledge_GatingClaimsCarryTheApprovalsPrecondition(t *testing.T) {
	var offenders []string
	checked := 0
	for name, claims := range architextClaims(t) {
		for _, claim := range claims {
			lower := strings.ToLower(claim)
			if !strings.Contains(lower, "browser_evaluate") {
				continue
			}
			if !strings.Contains(lower, "gated") && !strings.Contains(lower, "gating") {
				continue
			}
			checked++
			if strings.Contains(lower, "approvals.enabled") {
				continue
			}
			offenders = append(offenders, name+": "+claim)
		}
	}
	if checked == 0 {
		t.Fatal("no gating claim about browser_evaluate was found at all; the gate would pass vacuously and the claims it guards may have been renamed")
	}
	if len(offenders) > 0 {
		t.Errorf("self-knowledge claims that browser_evaluate is gated WITHOUT naming the approvals.enabled precondition:\n  %s\n\n"+
			"Gating only blocks under approvals.enabled=true; with approvals off the tool executes with a warning.\n"+
			"This data is what the agent reads to answer questions about itself, so an unconditional claim here\n"+
			"tells an operator an RCE-equivalent tool is protected when it is not.",
			strings.Join(offenders, "\n  "))
	}
}

// The same discipline for camera_capture. It is default-gated (like browser_evaluate), but that
// approval gate only blocks under approvals.enabled=true. A self-knowledge claim that camera_capture
// is gated must carry that precondition, or an operator asking "is my camera capture confirmed before
// it fires?" is told yes on the configuration where the approval gate is a no-op (camera.require_consent
// is the separate hard gate for that case).
func TestSelfKnowledge_CameraGatingClaimsCarryTheApprovalsPrecondition(t *testing.T) {
	var offenders []string
	checked := 0
	for name, claims := range architextClaims(t) {
		for _, claim := range claims {
			lower := strings.ToLower(claim)
			if !strings.Contains(lower, "camera_capture") {
				continue
			}
			if !strings.Contains(lower, "gated") && !strings.Contains(lower, "gating") && !strings.Contains(lower, "gate") {
				continue
			}
			checked++
			if strings.Contains(lower, "approvals.enabled") {
				continue
			}
			offenders = append(offenders, name+": "+claim)
		}
	}
	if checked == 0 {
		t.Fatal("no gating claim about camera_capture was found; the gate would pass vacuously and the claim it guards may have been renamed")
	}
	if len(offenders) > 0 {
		t.Errorf("self-knowledge claims that camera_capture is gated WITHOUT naming the approvals.enabled precondition:\n  %s\n\n"+
			"The auto-gate only blocks under approvals.enabled=true; with approvals off the capture fires with a warning and records consent as unconfirmed (camera.require_consent is the separate hard gate for that case).",
			strings.Join(offenders, "\n  "))
	}
}

// The behaviour the corrected claim describes: browser_evaluate joins the gated set from the BROWSER
// flag alone, with no operator listing, and the set blocks only under approvals.enabled=true.
func TestEffectiveGatedTools_AddsBrowserEvaluateFromTheBrowserFlagAlone(t *testing.T) {
	cfg := &core.Config{}
	cfg.Browser.Enabled = true

	got := effectiveGatedTools(cfg)
	if !hasGatedTool(got, "browser_evaluate") {
		t.Errorf("browser_evaluate must be gated whenever the browser runtime is enabled, got %v", got)
	}
}

// ...and does NOT when the browser is off, so an instance with no browser does not carry a gate for
// a tool it cannot call. An always-on entry would also make the claim above unfalsifiable.
func TestEffectiveGatedTools_NoBrowserNoAutoGate(t *testing.T) {
	cfg := &core.Config{}
	cfg.Browser.Enabled = false

	if got := effectiveGatedTools(cfg); hasGatedTool(got, "browser_evaluate") {
		t.Errorf("with the browser runtime off there is nothing to gate, got %v", got)
	}
}

// The operator's own list is preserved: the auto-gate ADDS, it does not replace.
func TestEffectiveGatedTools_PreservesTheOperatorsList(t *testing.T) {
	cfg := &core.Config{}
	cfg.Browser.Enabled = true
	cfg.Approvals.GatedTools = []string{"bash", "browser_evaluate"}

	got := effectiveGatedTools(cfg)
	if !hasGatedTool(got, "bash") {
		t.Error("the operator's own gated tools must survive the auto-gate")
	}
	// And must not be duplicated when the operator already listed it.
	n := 0
	for _, g := range got {
		if g == "browser_evaluate" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("browser_evaluate appears %d times; a duplicate entry misreports the gated surface", n)
	}
}

func hasGatedTool(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// The other half of the fix: an operator running browser-enabled + approvals-disabled must learn
// from their OWN daemon that the auto-gate is not in force, rather than from reading the source or
// the corrected architecture note.
//
// It advises and does not restrict. Forcing approvals on because we disapprove of the combination
// would be parenting, and the operator turned them off deliberately.
func TestEffectiveGatedTools_WarnsWhenTheAutoGateIsInert(t *testing.T) {
	cfg := &core.Config{}
	cfg.Browser.Enabled = true
	cfg.Approvals.Enabled = false

	out := captureLogs(t, func() { effectiveGatedTools(cfg); flushBootAdvisories() })

	for _, want := range []string{"browser_evaluate", "approvals.enabled=false", "RCE-equivalent"} {
		if !strings.Contains(out, want) {
			t.Errorf("the boot advisory must mention %q so the operator can act on it; got: %s", want, out)
		}
	}
}

// ...and stays quiet when the gate IS in force. A warning that fires on the healthy configuration is
// one an operator learns to ignore, at which point it no longer warns about anything.
func TestEffectiveGatedTools_SilentWhenTheGateIsEffective(t *testing.T) {
	cfg := &core.Config{}
	cfg.Browser.Enabled = true
	cfg.Approvals.Enabled = true

	if out := captureLogs(t, func() { effectiveGatedTools(cfg); flushBootAdvisories() }); strings.Contains(out, "approvals.enabled=false") {
		t.Errorf("approvals are ON, so the gate is effective and there is nothing to warn about; got: %s", out)
	}
}

func captureLogs(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()
	fn()
	return buf.String()
}
