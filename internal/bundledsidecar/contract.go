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
//     artifact (KOP-56 (#289)), which no unit test of the fetcher itself could notice;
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
	"roboticus/internal/core"
	"roboticus/internal/voice"
)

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
				// The engine binary is the SECOND provisioned artifact and the literal KOP-56 (#289) case:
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
					{Pkg: "internal/pipeline/botcmd", Name: "TestLatestExecutedModel_ReturnsLastExecutedRoute"},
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
					"the compile-time pin llm.BundledNomicGGUF, and memory.embedding_engine=" + core.BundledRuntimeName + " selects that pin " +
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
				// The capability domain's checkEmbedderTier probes the embedder's LIVE tier through
				// llm.BuildEmbedder (the mechanic-side buildEmbedder seam) and proposes
				// `roboticus models provision-embedder` when a configured semantic embedder has
				// silently dropped to the n-gram floor. The witness is that resolver, referenced from
				// internal/mechanic, matching how the chat and whisper cells name the subsystem symbol
				// the mechanic reaches for; the named tests pin the check's behaviour.
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/llm", Name: "BuildEmbedder"}},
				Tests: []TestRef{
					{Pkg: "internal/mechanic", Name: "TestCheckEmbedderTier_ReportsTheSilentDropToTheNgramFloor"},
					{Pkg: "internal/mechanic", Name: "TestCheckEmbedderTier_ReportsNothingWhenTheSemanticTierIsLive"},
				},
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
	{
		// The macOS on-device Speech helper. It is bundled - roboticus builds, ships, provisions and
		// resolves it - but it is materially different from the three engine sidecars above: it ships
		// a thin HELPER over Apple's SFSpeechRecognizer, and the engine and model are the OS's. The
		// evidence below is adapted to that truth rather than dogmatically templated: the name is the
		// honest helper name (OSHelper), the "pinned by bytes" requirement has no downloaded engine
		// model to pin and is a justified exemption, "readiness probes the endpoint" is the helper's
		// no-prompt status mode, and "loud fallback" is the enforced on-device refusal.
		ID:       "macos-speech",
		Name:     voice.BackendMacOSSpeech,
		Role:     "speech-to-text",
		OSHelper: true,
		Evidence: map[Requirement]Evidence{
			OneName: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "MacOSSpeechBackendName"}},
			},
			PinnedArtifact: {
				Kind: Exemption,
				Reason: "there is no downloaded engine model to pin by bytes: the recognizer and the locale model are the " +
					"operating system's (Apple's on-device SFSpeechRecognizer), not an artifact roboticus fetches, so a Repo/File/SHA256 " +
					"spin like whisper's WhisperSpec has nothing to describe. The one artifact roboticus does ship, the roboticus-speech " +
					"helper binary, is provisioned through the installer with a release SHA256SUMS check and ad-hoc code signing rather than a " +
					"compile-time byte pin in source. WHAT CAN DRIFT: the helper binary carries no source-level byte pin, so a change to how the " +
					"CI job builds or names the asset is caught only by the install-time SHA256SUMS verification and the asset-name test, not by a " +
					"structural pin here; and because the recognition model is the OS's, an OS update can change the on-device model under a given " +
					"locale with nothing in this contract able to detect it - the status-mode on-device availability probe (requirement 6) is the " +
					"only guard, and it reports availability, not model identity.",
			},
			ProvisioningWired: {
				// The installer chain: applySpeechRuntimeUpdate calls the shared fetch/verify/sign/install
				// applyBundledSidecarRuntimeUpdate, and is itself called by runUpdateAll (the live
				// `roboticus upgrade` path). Unwiring it leaves the helper unprovisioned with nothing
				// fetching the bytes, the exec-per-call analogue of KOP-56 (#289). The entry is applySpeechRuntimeUpdate
				// because its caller runUpdateAll is a top-level function; runUpdateAll's own caller is the
				// cobra RunE closure in a var initializer, which the chain scanner does not descend into.
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "cmd/updatecmd", Name: "applyBundledSidecarRuntimeUpdate"},
					{Pkg: "cmd/updatecmd", Name: "applySpeechRuntimeUpdate"},
				},
			},
			FailQuiet: {
				Kind:  NamedTest,
				Tests: []TestRef{{Pkg: "internal/voice", Name: "TestResolveMacOSSpeechExecutable_RejectsMissingConfiguredPath"}},
			},
			CoherenceValidated: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "Config.validateVoiceCoherence"}},
				Tests: []TestRef{
					{Pkg: "internal/core", Name: "TestConfig_Validate_MacOSSpeechOnNonDarwinRejected"},
					{Pkg: "internal/core", Name: "TestConfig_Validate_MacOSSpeechOnDarwinAccepted"},
				},
			},
			ReadinessProbesEndpoint: {
				// The "endpoint" the helper is probed at is its no-prompt status mode, not an HTTP port:
				// it reports authorization and on-device availability, the real-capability answer
				// requirement 6 requires. There is ONE authoritative probe, owned by the mechanic's
				// checkMacOSSpeechAuthorization; the status probe is reached through a function-valued
				// seam so it is testable off a granted Mac, which the AST chain check cannot follow, so
				// the behaviour is pinned by the mechanic's readiness tests instead - honestly weaker,
				// and stated so.
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/mechanic", Name: "TestCheckMacOSSpeechAuthorization_ReportsUngrantedRecognizer"},
					{Pkg: "internal/mechanic", Name: "TestCheckMacOSSpeechAuthorization_ReportsOnDeviceUnavailable"},
				},
			},
			LoudFallback: {
				// The enforced on-device refusal: a result not confirming on_device is refused rather
				// than silently accepted as an Apple-server transcript. This is the mac analogue of
				// whisper's refuse-rather-than-degrade, pinned by the pure refusal test.
				Kind:  NamedTest,
				Tests: []TestRef{{Pkg: "internal/voice", Name: "TestMacOSSpeechOnDeviceRefusal_RefusesOffDevice"}},
			},
			MechanicCoverage: {
				// internal/mechanic's checkMacOSSpeechAuthorization probes the helper's status through
				// voice.ProbeMacOSSpeechReadiness (the buildMacOSSpeechStatus seam) and proposes an
				// actionable Speech Recognition grant. The witness is that probe symbol, referenced from
				// internal/mechanic, matching how the whisper cell names LocalBackendProblems.
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/voice", Name: "ProbeMacOSSpeechReadiness"}},
			},
			OutputNamesEngineAndModel: {
				// Every transcript names Apple's on-device recognizer and the locale truthfully, never a
				// fabricated Roboticus model id, pinned by the pure attribution test.
				Kind:  NamedTest,
				Tests: []TestRef{{Pkg: "internal/voice", Name: "TestMacOSSpeechAttribution_NamesRecognizerAndLocale"}},
			},
		},
	},
	{
		ID:   "controller",
		Name: core.BundledRuntimeName,
		Role: "shadow controller",
		Evidence: map[Requirement]Evidence{
			OneName: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/core", Name: "BundledRuntimeName"}},
			},
			PinnedArtifact: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/llm", Name: "GGUFSpec"}},
				Tests:   []TestRef{{Pkg: "internal/llm", Name: "TestEffectiveControllerHost_DisabledByDefaultAndNeverInChatProviders"}},
			},
			ProvisioningWired: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/llm", Name: "ProvisionGGUF"},
					{Pkg: "internal/daemon", Name: "Daemon.runControllerSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.launchControllerSidecar"},
					{Pkg: "internal/daemon", Name: "Daemon.startControllerSidecar"},
				},
			},
			FailQuiet: {
				Kind:  NamedTest,
				Tests: []TestRef{{Pkg: "internal/daemon", Name: "TestStartControllerSidecar_DisabledByDefaultIsNoOp"}},
			},
			CoherenceValidated: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/llm", Name: "TestEffectiveControllerHost_DisabledByDefaultAndNeverInChatProviders"},
					{Pkg: "internal/llm", Name: "TestControllerSidecarPort_DistinctFromAllOtherSidecars"},
				},
			},
			ReadinessProbesEndpoint: {
				Kind: Structural,
				Symbols: []Symbol{
					{Pkg: "internal/daemon", Name: "probeControllerHealth"},
					{Pkg: "internal/daemon", Name: "Daemon.runControllerSidecar"},
				},
				Tests: []TestRef{{Pkg: "internal/llm", Name: "TestControllerClient_TargetsConfiguredPort"}},
			},
			LoudFallback: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/daemon", Name: "TestQuiesceBundledSidecars_StopsControllerSidecar"},
				},
			},
			MechanicCoverage: {
				Kind:    Structural,
				Symbols: []Symbol{{Pkg: "internal/llm", Name: "EffectiveControllerHost"}},
			},
			OutputNamesEngineAndModel: {
				Kind: NamedTest,
				Tests: []TestRef{
					{Pkg: "internal/daemon", Name: "TestControllerLlamaServerArgs_DefaultsAndOverrides"},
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
