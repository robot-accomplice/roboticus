// contract_types.go carries the vocabulary of the bundled-sidecar contract: the nine Requirements, the
// EvidenceKind taxonomy, and the Symbol/TestRef/Evidence/Sidecar records an entry is built from. The
// enumeration itself (Bundled) and the exemption accessor live in contract.go, which carries the design
// rationale for why this package exists. Split from contract.go to hold the ~500-line file cap.
package bundledsidecar

import "fmt"

// Requirement is one of the nine obligations a bundled sidecar owes. The numbering is the design
// spec's, so a failure message and the spec's table refer to the same item.
type Requirement int

const (
	// OneName: ONE friendly process name, `bundled-<engine>.cpp`, declared exactly once. Every
	// other package aliases that declaration. A second literal held equal by a drift test is the
	// failure: a drift test proves the copies agree today, it does not stop the copy existing, and
	// the copy is what lets a rename half-land.
	OneName Requirement = iota + 1
	// PinnedArtifact: the engine and model are pinned BY BYTES - repo + file + sha256 plus a way to
	// locate the bytes - never defaulted to "whatever the server had loaded".
	PinnedArtifact
	// ProvisioningWired: a fetcher AND a live non-test caller, from the daemon entry point down to
	// the fetch. This is the KOP-56 (#289) requirement: writing a provisioner is easy, wiring it and proving
	// it runs is the part that was skipped.
	ProvisioningWired
	// FailQuiet: disabled by default; enabled-but-unusable leaves the daemon serving everything
	// else instead of half-starting or crashing.
	FailQuiet
	// CoherenceValidated: an enabled-but-unconfigured sidecar is rejected at config-validate time,
	// not discovered later as a timeout.
	CoherenceValidated
	// ReadinessProbesEndpoint: readiness asks the ENDPOINT what it is serving. Config says what was
	// intended; only the endpoint says what is loaded.
	ReadinessProbesEndpoint
	// LoudFallback: if the sidecar is unusable and something else takes over, the operator surface
	// says so. A sidecar that REFUSES rather than falls back satisfies this by having that refusal
	// pinned, so nobody can quietly add a degrade later.
	LoudFallback
	// MechanicCoverage: the mechanic can see this sidecar on day one. A subsystem the maintenance
	// plane cannot see degrades for months while every dashboard reads green.
	MechanicCoverage
	// OutputNamesEngineAndModel: every output names the engine and the model that produced it. A
	// record attributable only to "whisper" or "the local model" cannot be forensically trusted.
	OutputNamesEngineAndModel
)

// Requirements is the contract in order. The gate iterates this, so a requirement added here fails
// every entry that has not classified it - which is the point.
var Requirements = []Requirement{
	OneName, PinnedArtifact, ProvisioningWired, FailQuiet, CoherenceValidated,
	ReadinessProbesEndpoint, LoudFallback, MechanicCoverage, OutputNamesEngineAndModel,
}

// String names the requirement for failure messages.
func (r Requirement) String() string {
	switch r {
	case OneName:
		return "1 one name, declared once"
	case PinnedArtifact:
		return "2 artifact pinned by bytes"
	case ProvisioningWired:
		return "3 provisioning wired to a live caller"
	case FailQuiet:
		return "4 disabled by default, fail quiet"
	case CoherenceValidated:
		return "5 coherence validated before runtime"
	case ReadinessProbesEndpoint:
		return "6 readiness probes the endpoint"
	case LoudFallback:
		return "7 loud fallback, or a pinned refusal"
	case MechanicCoverage:
		return "8 mechanic coverage"
	case OutputNamesEngineAndModel:
		return "9 output names engine and model"
	default:
		return fmt.Sprintf("unknown requirement %d", int(r))
	}
}

// Symbol is a package-qualified Go symbol the gate resolves against the source tree. Pkg is the
// module-relative package directory ("internal/llm"); Name is a top-level identifier ("ProvisionGGUF"),
// a method ("Daemon.runChatSidecar"), or a type ("GGUFSpec"). Unexported symbols are legal: the gate
// reads the AST, so it sees what the compiler sees rather than what is exported.
type Symbol struct {
	Pkg  string
	Name string
}

// String renders "internal/llm.ProvisionGGUF".
func (s Symbol) String() string { return s.Pkg + "." + s.Name }

// TestRef names the test that proves a behaviour. The gate checks the test EXISTS and is not
// skipped; a named test that was deleted or turned into a skip stops being evidence, and the entry
// that leaned on it must fail rather than keep claiming the property.
type TestRef struct {
	Pkg  string
	Name string
}

// String renders "internal/voice.TestWhisperServerTranscriber_SuccessNamesConfiguredModel".
func (t TestRef) String() string { return t.Pkg + "." + t.Name }

// EvidenceKind says HOW a requirement is satisfied, which is the crux of this contract: the nine
// requirements differ in how checkable they are, and pretending otherwise is how a gate becomes a
// checklist.
type EvidenceKind int

const (
	// Structural: the requirement is a property of the SOURCE, so the gate checks the source. The
	// requirement decides which check runs; the entry only supplies the symbols it runs against.
	Structural EvidenceKind = iota + 1
	// NamedTest: the requirement is a property of BEHAVIOUR, provable only by running code. The
	// entry names the test that runs it and the gate verifies that test still exists and is not
	// skipped. This is weaker than Structural on purpose, and it is honest about being weaker: it
	// pins the evidence rather than the behaviour.
	NamedTest
	// Exemption: this sidecar genuinely cannot satisfy the requirement. Reason must name WHAT CAN
	// DRIFT as a result, so the entry is a work item rather than a shrug. An exemption is a
	// documented decision; silence is what this registry forbids.
	Exemption
)

// Evidence is how ONE sidecar satisfies ONE requirement.
//
// Structural evidence may ALSO name tests, and when it does the gate checks them too - a structural
// fact plus the behavioural test that gives it meaning is strictly stronger than either alone, and
// nothing about naming a test relaxes the structural check.
type Evidence struct {
	Kind EvidenceKind
	// Symbols are the requirement's structural inputs, in the order its checker expects. For a
	// chain check (requirements 3 and 6) they read callee-first: Symbols[0] must be called by
	// Symbols[1], and so on up to an entry point that itself has a live non-test caller.
	Symbols []Symbol
	// Chains are ADDITIONAL callee-first chains, checked exactly like Symbols, for a sidecar that
	// provisions more than one artifact. The chat host provisions two - the model and, on a GPU
	// host, the engine binary - and KOP-56 (#289) was the BINARY: a provisioner shipped with its read side
	// live and nothing fetching the artifact. One chain over the GGUF fetch leaves the case this
	// contract's header cites ungated, so each provisioned artifact gets its own chain.
	Chains [][]Symbol
	// Tests prove behaviour. Required for NamedTest, optional for Structural, forbidden otherwise.
	Tests []TestRef
	// Reason is required for Exemption and must name what can drift.
	Reason string
}

// Sidecar is one process roboticus ships, provisions and manages.
type Sidecar struct {
	// ID is the registry key, stable across renames of everything else.
	ID string
	// Name is the friendly process name. For a bundled ENGINE it is `bundled-<engine>.cpp`: the
	// prefix asserts three things - I came with roboticus, this is the engine I am running, and I am
	// NOT the operator's own installation of that engine. For an OS-helper (OSHelper true) it is the
	// honest helper name instead, because there is no bundled engine to name; see OSHelper.
	Name string
	// OSHelper marks a bundled element that ships a thin HELPER over an OS-owned engine and model,
	// not a bundled engine binary plus model. The macOS Speech helper is the case: it wraps Apple's
	// SFSpeechRecognizer, and the recognizer and locale model are the operating system's. Its name
	// is therefore the honest helper name (voice.BackendMacOSSpeech), NOT `bundled-<engine>.cpp`,
	// which would falsely claim a bundled speech engine we do not ship - the exact false attribution
	// the transparency principle forbids. This flag changes the well-formedness NAME rule (an
	// OS-helper must NOT read as bundled-<engine>.cpp) and nothing else; every one of the nine
	// requirements still applies, adapted honestly to what the helper is.
	OSHelper bool
	// Role distinguishes two sidecars that legitimately share a name because they are the same
	// engine in two jobs (the llama.cpp chat host and the llama.cpp embedder).
	Role string
	// Evidence must classify every entry in Requirements. A requirement with no entry fails: an
	// unclassified requirement looks exactly like a satisfied one, which is the property that let
	// every defect in this file's header ship.
	Evidence map[Requirement]Evidence
}
