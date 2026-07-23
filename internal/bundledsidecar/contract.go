// contract.go enumerates every sidecar roboticus SHIPS, PROVISIONS and MANAGES, and records how
// each one satisfies the nine requirements a bundled sidecar owes.
//
// WHY THIS EXISTS, stated plainly because the reason is the whole design:
//
// A bundled sidecar is not a config knob. It is a second process holding a model in memory behind a
// loopback port, and every one of them has arrived by copying the shape of the last one at whatever
// call site the author happened to be holding. The damage that produced is specific and recorded:
//
//   - the chat host's friendly name was written as a literal in THREE packages, two of them held
//     equal to the first by drift tests, because core cannot import llm;
//   - a GPU binary provisioner shipped with its read side live and nothing ever fetching the
//     artifact (#289), which no unit test of the fetcher itself could notice;
//   - `primary=bundled-chat` with `local_chat_host.enable=false` produced a 600s timeout instead of
//     a config error;
//   - a chat host reported healthy while serving a 1.5B floor model, because status read config
//     rather than asking the endpoint what it had loaded.
//
// Every one of those is a per-sidecar oversight that looks complete at the site of the edit. Writing
// whisper-only rules would have repeated the root cause one level up, so this is a CONTRACT over an
// enumeration instead: same shape as internal/redact/boundary_registry.go and
// internal/mechanic/coverage_registry.go, which have already caught real defects by the same
// mechanism. Enumerate reality, require every entry classified, and record what cannot be satisfied
// rather than letting it be silent.
//
// The registry carries no verdicts. It carries the FACTS a requirement is asserted against - the
// symbol that declares the name, the chain of calls that proves provisioning runs, the test that
// proves a behaviour - and TestBundledSidecarContract goes and checks them against the tree. An
// entry claiming a symbol that does not exist, a chain whose links are broken, or a test that was
// deleted or skipped fails the gate. A hand-written boolean would be a checklist pretending to be a
// gate, which is the anti-pattern this package exists to end.
package bundledsidecar

import (
	"fmt"

	"roboticus/internal/core"
	"roboticus/internal/voice"
)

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
	// the fetch. This is the #289 requirement: writing a provisioner is easy, wiring it and proving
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
	// host, the engine binary - and #289 was the BINARY: a provisioner shipped with its read side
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
	// Name is the friendly process name: `bundled-<engine>.cpp`. The prefix asserts three things -
	// I came with roboticus, this is the engine I am running, and I am NOT the operator's own
	// installation of that engine. The third is why an operator's whisper-cli and this sidecar can
	// coexist, and why a transcript must say which produced it.
	Name string
	// Role distinguishes two sidecars that legitimately share a name because they are the same
	// engine in two jobs (the llama.cpp chat host and the llama.cpp embedder).
	Role string
	// Evidence must classify every entry in Requirements. A requirement with no entry fails: an
	// unclassified requirement looks exactly like a satisfied one, which is the property that let
	// every defect in this file's header ship.
	Evidence map[Requirement]Evidence
}

// Bundled is the enumeration. A process supervised as a bundled sidecar and absent here is caught by
// TestBundledSidecarRegistry_CoversEverySupervisedSidecar, so this list cannot silently fall behind
// the tree the way a hand-maintained inventory does.
var Bundled = []Sidecar{
	{
		ID:   "chat",
		Name: core.BundledRuntimeName,
		Role: "chat host",
		Evidence: map[Requirement]Evidence{
			OneName: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "BundledRuntimeName"}},
			},
			PinnedArtifact: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/llm", Name: "GGUFSpec"}},
				Tests: []TestRef{
					{Pkg: "internal/llm", Name: "TestBundledChatGGUF_IsWellFormedPin"},
					{Pkg: "internal/llm", Name: "TestEffectiveChatHost_HonestDegradeWhenNoModel"},
				},
			},
			ProvisioningWired: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ProvisionGGUF"},
					{Pkg: "internal/daemon", Name: "Daemon.runChatSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.runChatWithGPUFallback"},
					{Pkg: "internal/daemon", Name: "Daemon.launchChatSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.startChatSidecar"},
				},
				// The engine binary is the SECOND provisioned artifact and the literal #289 case:
				// the GPU backend fetcher, wired to the chat sidecar's boot path. Unwiring it
				// leaves a live read side (DeployedGPUBackend) with nothing fetching the bytes,
				// which the GGUF chain above cannot see.
				Chains: [][]Symbol{{
					{Pkg: "internal/llm", Name: "ProvisionGPUBinaryBackend"},
					{Pkg: "internal/daemon", Name: "Daemon.maybeProvisionPreferredGPUBackend"},
				}},
			},
			FailQuiet: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/daemon", Name: "TestStartChatSidecar_NoopWhenDisabledByDefault"},
					{Pkg: "internal/daemon", Name: "TestStartChatSidecar_NoopWhenEnabledButNoModel"},
					{Pkg: "internal/daemon", Name: "TestStartChatSidecar_NoopWhenBinaryMissing"},
				},
			},
			CoherenceValidated: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "Config.validateModelsCoherence"}},
				Tests: []TestRef{
					{Pkg: "internal/core", Name: "TestConfig_Validate_BundledPrimaryRequiresEnabledChatHost"},
					{Pkg: "internal/core", Name: "TestConfig_Validate_BundledFallbackRequiresEnabledChatHost"},
				},
			},
			ReadinessProbesEndpoint: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ProbeBundledChatModel"},
					{Pkg: "internal/statusview", Name: "BuildSnapshot"},
				},
				Tests: []TestRef{{Pkg: "internal/llm", Name: "TestProbeBundledChatModel"}},
			},
			LoudFallback: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/pipeline", Name: "TestCmdStatus_TellsTheTruth"},
					{Pkg: "internal/pipeline", Name: "TestPresentUserVisibleFailure_NamesBreakerOpenDistinctly"},
				},
			},
			MechanicCoverage: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "DeriveLocalChatHostCtxSize"}},
			},
			OutputNamesEngineAndModel: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/llm", Name: "TestSidecarChatProvider_ShapeAndRoutingSpec"},
					{Pkg: "internal/pipeline", Name: "TestLatestExecutedModel_ReturnsLastExecutedRoute"},
				},
			},
		},
	},
	{
		ID:   "embedder",
		Name: core.BundledRuntimeName,
		Role: "embedder",
		Evidence: map[Requirement]Evidence{
			OneName: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "BundledRuntimeName"}},
			},
			PinnedArtifact: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/llm", Name: "GGUFSpec"}},
				Tests:   []TestRef{{Pkg: "internal/llm", Name: "TestBundledNomicGGUF_DownloadURLIsPinnedRevision"}},
			},
			ProvisioningWired: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ProvisionGGUF"},
					{Pkg: "internal/daemon", Name: "Daemon.runEmbedderSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.launchEmbedderSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.startEmbedderSidecar"},
				},
			},
			FailQuiet: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/daemon", Name: "TestStartEmbedderSidecar_NoopWhenEngineNotBundled"},
					{Pkg: "internal/daemon", Name: "TestStartEmbedderSidecar_NoopWhenBinaryMissing"},
				},
			},
			CoherenceValidated: {
				Kind: Exemption,
				Reason: "the embedder has no operator-supplied artifact fields to be incoherent about: its GGUF is " +
					"the compile-time pin llm.BundledNomicGGUF, and memory.embedding_engine=bundled selects that pin " +
					"unconditionally, so there is no enabled-but-unconfigured state for a validator to reject. WHAT CAN " +
					"DRIFT: the day the embedder gains a config-supplied spec the way the chat host has one, an enabled " +
					"embedder with a half-pinned model becomes reachable with nothing rejecting it at validate time, and " +
					"it will present as a provisioning failure at daemon start rather than as a config error.",
			},
			ReadinessProbesEndpoint: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ValidateSidecarEmbeddings"},
					{Pkg: "internal/daemon", Name: "Daemon.runEmbedderSidecar"},
				},
				Tests: []TestRef{
					{Pkg: "internal/llm", Name: "TestValidateSidecarEmbeddings_RejectsWrongDimension"},
					{Pkg: "internal/daemon", Name: "TestProbeEmbedderHealth"},
				},
			},
			LoudFallback: {
				Kind:  NamedTest,
				Tests: []TestRef{{Pkg: "internal/llm", Name: "TestMode_TracksRuntimeFallbackNotConfig"}},
			},
			MechanicCoverage: {
				Kind: Exemption,
				Reason: "no mechanic domain looks at the bundled embedder. The chat host is covered twice (the autonomic " +
					"domain repairs its context window, the model-fit domain judges its GGUF against host RAM) and the " +
					"whisper sidecar is covered by the capability domain, but the embedder has no check in any domain. " +
					"WHAT CAN DRIFT: an instance whose embedder sidecar failed validation and fell back to the n-gram " +
					"floor keeps embedding at the floor indefinitely - recall quietly degrades and every persisted vector " +
					"written in that window is in the wrong space - and `roboticus mechanic` reports nothing. The state to " +
					"judge from IS durable and already written: every embeddings row carries dimensions and " +
					"embedding_version, so rows at the n-gram floor width (llm.ngramDim) written while " +
					"memory.embedding_engine=bundled are readable with no live daemon. What is undecided is the DESIGN - " +
					"which mechanic domain owns the check, and what count or age of floor-width rows should fire rather " +
					"than nag - so this is recorded as pending design, not as unobservable.",
			},
			OutputNamesEngineAndModel: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/llm", Name: "TestSidecarProvider_BindsAndEmbedsViaOpenAIPath"},
					{Pkg: "internal/llm", Name: "TestSidecarRuntimeToken_DistinctFingerprintFromOllama"},
				},
			},
		},
	},
	{
		ID:   "whisper",
		Name: voice.BackendBundledWhisper,
		Role: "speech-to-text",
		Evidence: map[Requirement]Evidence{
			OneName: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/voice", Name: "BackendBundledWhisper"}},
			},
			PinnedArtifact: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "WhisperSpec"}},
				Tests:   []TestRef{{Pkg: "internal/core", Name: "TestWhisperSpec_IsConfigured"}},
			},
			ProvisioningWired: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ProvisionGGUF"},
					{Pkg: "internal/daemon", Name: "Daemon.runWhisperSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.startWhisperSidecar"},
				},
			},
			FailQuiet: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/daemon", Name: "TestWhisperSidecar_DisabledIsANoop"},
					{Pkg: "internal/daemon", Name: "TestWhisperSidecar_UnprovisionedStaysDownAndIsReported"},
				},
			},
			CoherenceValidated: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "Config.validateVoiceCoherence"}},
				Tests: []TestRef{
					{Pkg: "internal/core", Name: "TestConfig_Validate_WhisperSidecarEnabledMissingSHA256Rejected"},
					{Pkg: "internal/core", Name: "TestConfig_Validate_WhisperSidecarEnabledMissingModelNameRejected"},
				},
			},
			ReadinessProbesEndpoint: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/voice", Name: "probeWhisperAttestation"},
					{Pkg: "internal/voice", Name: "whisperSidecarEndpointProblem"},
				},
				Tests: []TestRef{
					{Pkg: "internal/voice", Name: "TestWhisperSidecarReadiness_ReportsAnUnreachableEndpoint"},
					{Pkg: "internal/voice", Name: "TestWhisperSidecarReadiness_ReportsAnEndpointServingADifferentArtifact"},
				},
			},
			LoudFallback: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/voice", Name: "TestWhisperSidecarUnusableRefusesRatherThanDegrading"},
					{Pkg: "internal/voice", Name: "TestWhisperSidecarReadiness_EveryProblemSaysNothingFallsBack"},
				},
			},
			MechanicCoverage: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/voice", Name: "LocalBackendProblems"}},
			},
			OutputNamesEngineAndModel: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/voice", Name: "TestWhisperServerTranscriber_SuccessNamesConfiguredModel"},
					{Pkg: "internal/voice", Name: "TestWhisperServerTranscriber_ModelMismatchFailsClosed"},
				},
			},
		},
	},
}

// RecordedExemption is one requirement a sidecar cannot satisfy, with the drift it admits.
type RecordedExemption struct {
	SidecarID   string
	Role        string
	Requirement Requirement
	Reason      string
}

// Exemptions is the in-package accessor the contract gate reads the exemption set through: it
// derives "what does this contract NOT guarantee" from the registry rather than from prose, so the
// answer cannot fall behind the entries. Nothing outside this package consumes it yet, so the set
// is legible to the gate and to a reader of this file, NOT to an operator surface.
func Exemptions() []RecordedExemption {
	var out []RecordedExemption
	for _, s := range Bundled {
		for _, r := range Requirements {
			if e, ok := s.Evidence[r]; ok && e.Kind == Exemption {
				out = append(out, RecordedExemption{
					SidecarID: s.ID, Role: s.Role, Requirement: r, Reason: e.Reason,
				})
			}
		}
	}
	return out
}
