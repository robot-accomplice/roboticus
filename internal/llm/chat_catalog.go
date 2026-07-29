package llm

import (
	"strings"

	"roboticus/internal/core"
)

// CatalogGGUFByRepoFile returns the authoritative GGUFSpec the framework SHIPS for a (repo, file)
// pair, searching the hardware catalog and the eval candidates. Match is case-insensitive on
// repo+file (the model identity). ok=false for a repo/file the framework does not ship (a genuinely
// custom operator pin). This is the source of truth for provisioning byte-facts of a supplied model,
// so a drift-prone config copy never has to be kept in sync by hand.
func CatalogGGUFByRepoFile(repo, file string) (GGUFSpec, bool) {
	repo, file = strings.TrimSpace(repo), strings.TrimSpace(file)
	if repo == "" || file == "" {
		return GGUFSpec{}, false
	}
	for _, set := range [][]ChatModel{chatModelCatalog, chatModelEvalCandidates} {
		for _, m := range set {
			if strings.EqualFold(m.GGUF.Repo, repo) && strings.EqualFold(m.GGUF.File, file) {
				return m.GGUF, true
			}
		}
	}
	return GGUFSpec{}, false
}

// The local-chat-model catalog backs a HARDWARE-AWARE suggestion: rather than
// pinning one arbitrary default, `roboticus setup` detects the machine's RAM and
// suggests the largest catalog model that comfortably fits. Every entry is a real
// SHA-pinned GGUF (immutable commit revision + Git-LFS content SHA256, resolved
// from the HF API and validated against the same method that reproduces the
// known-good BundledNomicGGUF embedder pin), so ProvisionGGUF fetches and verifies
// it reproducibly and tamper-evidently. All entries are instruct models in Q4_K_M
// with clean licenses (Apache-2.0 or MIT) so a bundled-download default carries no
// commercial restriction.

// GiB is one binary gigabyte, used for the catalog's RAM thresholds.
const GiB = 1 << 30

// ChatModel is a curated local chat model plus the hardware it suits.
type ChatModel struct {
	// ID is the stable, human-typable identifier the advisor tool and CLI use to
	// reference this model (e.g. "qwen2.5-7b").
	ID string
	// Label is the human-facing name shown in the suggestion, including the license
	// (e.g. "Qwen2.5 7B Instruct (Apache-2.0)").
	Label string
	// MinRAMBytes is the minimum total system RAM at which this model is suggested.
	MinRAMBytes uint64
	// GGUF is the SHA-pinned model file.
	GGUF GGUFSpec
	// ActiveParamsBillions is how many parameters actually run per token, which for a
	// mixture-of-experts model is FAR fewer than the weights on disk. Zero means dense: active equals
	// total, and speed is derived from the file size exactly as before.
	//
	// It exists because footprint and speed are different axes and a MoE separates them (#249). The
	// selector's prior is "bigger file = slower", which is true of dense models and wrong here:
	// Qwen3-30B-A3B is 17.3 GB on disk, the largest entry in this catalog, and it measurably OUTRUNS
	// the 4.4 GB 7B (~22 tok/s against ~7-10). Without this field, adding a MoE to the catalog would
	// rank it as the slowest option available.
	ActiveParamsBillions float64
}

// chatModelCatalog is ordered ascending by MinRAMBytes (floor first). SelectChatModel
// relies on that ordering.
var chatModelCatalog = []ChatModel{
	{
		ID:          "qwen2.5-1.5b",
		Label:       "Qwen2.5 1.5B Instruct (Apache-2.0)",
		MinRAMBytes: 4 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-1.5B-Instruct-GGUF",
			Revision: "9eadc66189c7641e1ddd226b8267a9119b2ce2d4",
			// The floor's filename is declared in core, not here: core cannot import llm, and
			// config repair heals stale bundled routing pins onto a route naming THIS file. One
			// declaration means swapping the packaged floor cannot leave config repair healing
			// installs onto a GGUF that no longer ships.
			File:   core.BundledChatFloorGGUFFile,
			SHA256: "1adf0b11065d8ad2e8123ea110d1ec956dab4ab038eab665614adba04b6c3370",
			Size:   986048768,
		},
	},
	{
		ID:          "phi-3.5-mini",
		Label:       "Phi-3.5-mini Instruct (MIT)",
		MinRAMBytes: 8 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Phi-3.5-mini-instruct-GGUF",
			Revision: "6d70da17e749a471ccb62ade694486011a75cda3",
			File:     "Phi-3.5-mini-instruct-Q4_K_M.gguf",
			SHA256:   "e4165e3a71af97f1b4820da61079826d8752a2088e313af0c7d346796c38eff5",
			Size:     2393232672,
		},
	},
	{
		ID:          "qwen2.5-7b",
		Label:       "Qwen2.5 7B Instruct (Apache-2.0)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-7B-Instruct-GGUF",
			Revision: "8911e8a47f92bac19d6f5c64a2e2095bd2f7d031",
			File:     "Qwen2.5-7B-Instruct-Q4_K_M.gguf",
			SHA256:   "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423",
			Size:     4683074240,
		},
	},
	{
		ID:          "qwen2.5-14b",
		Label:       "Qwen2.5 14B Instruct (Apache-2.0)",
		MinRAMBytes: 32 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-14B-Instruct-GGUF",
			Revision: "05244aa5d871c661c80082a15d3bce44714d068d",
			File:     "Qwen2.5-14B-Instruct-Q4_K_M.gguf",
			SHA256:   "e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008",
			Size:     8988110976,
		},
	},
}

// chatModelEvalCandidates are SHA-pinned models under active comparative evaluation
// (the model-eval wave), provisionable BY ID via ChatModelByID so the eval can swap the
// bundled host to each one. They are deliberately NOT in chatModelCatalog (the hardware
// auto-pick) for two reasons:
//
//  1. Invariant: chatModelCatalog is one-model-per-RAM-tier, size-ascending, and
//     SelectChatModel/SelectChatModelWeighted rely on that ordering. Four ~8-9B models at
//     the 16GiB tier would break the size-ascending math and silently hijack the
//     cold-start nudge from the validated qwen2.5-7b.
//  2. License: chatModelCatalog promises Apache-2.0/MIT (an unrestricted bundled
//     default). NONE of these clear that bar — Ministral-8B is Mistral Research License
//     (NON-COMMERCIAL, ineligible as a bundled default), Llama-3.1 is the Llama 3.1
//     Community License, Gemma-2 is the Gemma Terms of Use (both commercial-OK but
//     custom-restricted). Promotion of an eval winner into chatModelCatalog therefore
//     requires an explicit operator license decision, not just a quality verdict.
var chatModelEvalCandidates = []ChatModel{
	{
		// Added 2026-07-29 to close a MEASURED gap, not a suspected one. On the 35-prompt
		// matrix the local Qwen2.5-3B primary WINS conversation (96%) and memory recall (91%)
		// outright, beating every cloud model exercised, and loses coding: the CODING oracle
		// reported "no top-level Upper matching the func Upper(string) string contract" on a
		// trivial row and failures climbed with complexity. That is a primary with one gap, and
		// nothing in the catalog was coding-tuned to route the gap to.
		//
		// Same family as the incumbent primary deliberately: identical chat template and
		// tool-calling behaviour, so the sidecar's chat-template validation gate has nothing new
		// to qualify. 4.68 GB of weights, 96 bytes off Qwen2.5-7B-Instruct, which is a known-
		// affordable footprint on this class of host. The 14B Coder would code better and is not
		// worth it: 14B on Metal here is measured slow with memory as the root cause.
		//
		// It is an EVAL CANDIDATE rather than a catalog entry because "is it actually better at
		// code" is a question for the harness, not for a hardware tier. Exercise it and see.
		ID:          "qwen2.5-coder-7b",
		Label:       "Qwen2.5 Coder 7B Instruct (Apache-2.0)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-Coder-7B-Instruct-GGUF",
			Revision: "1f629da0c8bed16b9e50cee91c70693650e66c35",
			File:     "Qwen2.5-Coder-7B-Instruct-Q4_K_M.gguf",
			SHA256:   "1664fccab734674a50763490a8c6931b70e3f2f8ec10031b54806d30e5f956b6",
			Size:     4683074336,
		},
	},
	{
		// Validated (2026-07-07, M4-base + LittleLamb) as the capability/speed sweet spot for
		// local tool-use: 3/3 correct multi-step tool turns that complete, where the 7B is too
		// slow (deadline) and the 1.5B too weak (0/3). NOT in chatModelCatalog because the Qwen
		// Research License is non-commercial (ineligible as a bundled default — Phi-3.5-mini is
		// the license-clean equivalent). Kept here so it is provisionable BY ID for a personal
		// instance without leaking into the hardware auto-pick.
		ID:          "qwen2.5-3b",
		Label:       "Qwen2.5 3B Instruct (Qwen Research License, non-commercial)",
		MinRAMBytes: 8 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-3B-Instruct-GGUF",
			Revision: "f302c64a2269a69fb27b2f9473b362f5bb8e78d8",
			File:     "Qwen2.5-3B-Instruct-Q4_K_M.gguf",
			SHA256:   "9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94",
			Size:     1929903264,
		},
	},
	{
		ID:          "llama-3.1-8b",
		Label:       "Llama 3.1 8B Instruct (Llama 3.1 Community License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Meta-Llama-3.1-8B-Instruct-GGUF",
			Revision: "bf5b95e96dac0462e2a09145ec66cae9a3f12067",
			File:     "Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf",
			SHA256:   "7b064f5842bf9532c91456deda288a1b672397a54fa729aa665952863033557c",
			Size:     4920739232,
		},
	},
	{
		ID:          "ministral-8b",
		Label:       "Ministral 8B Instruct 2410 (Mistral Research License, non-commercial)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Ministral-8B-Instruct-2410-GGUF",
			Revision: "b4e2ea74eb4eecb178aa88d482c3126b34ad0157",
			File:     "Ministral-8B-Instruct-2410-Q4_K_M.gguf",
			SHA256:   "bbe8d91c196491b1802b20aba121d2ef38945a8e6c6c6a8710bfd2ef393fe73f",
			Size:     4911500096,
		},
	},
	{
		ID:          "gemma-2-9b",
		Label:       "Gemma 2 9B Instruct (Gemma Terms of Use)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/gemma-2-9b-it-GGUF",
			Revision: "d731033f3dc4018261fd39896e50984d398b4ac5",
			File:     "gemma-2-9b-it-Q4_K_M.gguf",
			SHA256:   "13b2a7b4115bbd0900162edcebe476da1ba1fc24e718e8b40d32f6e300f56dfe",
			Size:     5761057728,
		},
	},
}

// ChatCatalog returns the curated local chat-model catalog (a copy, floor first).
// The advisor tool and CLI surface use it to ground recommendations in real,
// pinned options instead of model guesswork.
func ChatCatalog() []ChatModel {
	return append([]ChatModel(nil), chatModelCatalog...)
}

// FloorChatModel returns the safe floor model: the smallest, most-widely-runnable
// catalog entry. setup installs it as the always-runnable bootstrap, after which the
// running model helps the user pick a hardware-appropriate upgrade.
func FloorChatModel() ChatModel { return chatModelCatalog[0] }

// ChatModelByID looks up a model by its stable ID across both the curated catalog and
// the eval candidates, so the model-eval wave can provision a candidate by ID without it
// leaking into the hardware auto-pick (SelectChatModel*) or the curated recommendations.
func ChatModelByID(id string) (ChatModel, bool) {
	for _, m := range chatModelCatalog {
		if m.ID == id {
			return m, true
		}
	}
	for _, m := range chatModelEvalCandidates {
		if m.ID == id {
			return m, true
		}
	}
	return ChatModel{}, false
}

// FitsRAM reports whether this model's RAM tier is met by the given total system
// RAM (the floor always "fits" so the catalog can still recommend something).
func (m ChatModel) FitsRAM(totalRAMBytes uint64) bool {
	return totalRAMBytes >= m.MinRAMBytes || m.ID == chatModelCatalog[0].ID
}

// BundledChatGGUF is the safe FLOOR: the smallest catalog model, runnable on
// minimal hardware. It is the fallback EffectiveChatHost uses when the host is
// enabled without a config GGUF (e.g. a manual `enable = true` that did not go
// through setup). setup itself detects the hardware and writes a model-appropriate
// spec via SelectChatModel, which takes precedence over this floor.
//
// Populating a default does NOT enable the host on its own: EffectiveChatHost still
// requires LocalChatHostConfig.Enable, which defaults false, so existing installs
// are unaffected (degrade-not-regress).
var BundledChatGGUF = chatModelCatalog[0].GGUF

// chatModelRuntimeOverheadNumer/Denom express the resident memory a served GGUF carries
// beyond its file size (KV cache + runtime), ~25% — calibrated to observed RSS (the 14B-Q4's
// ~9.0GB GGUF runs ~11.4GB resident; phi-class ~1.25x likewise). An integer ratio keeps the
// fit math exact (no float drift).
const (
	chatModelRuntimeOverheadNumer = 5
	chatModelRuntimeOverheadDenom = 4
)

// EstimatedFootprintForSize estimates the resident memory a served GGUF of the given file
// size needs (weights + KV/runtime overhead). Exported so a caller holding only a size — e.g.
// the config's pinned [models.local_chat_host].gguf — computes the SAME footprint the catalog
// uses, without re-deriving the overhead ratio (DRY).
func EstimatedFootprintForSize(sizeBytes int64) uint64 {
	if sizeBytes <= 0 {
		return 0
	}
	return uint64(sizeBytes) * chatModelRuntimeOverheadNumer / chatModelRuntimeOverheadDenom
}

// EstimatedFootprintBytes estimates the resident memory the model needs when served: the
// GGUF weights plus KV-cache/runtime overhead. It fits a model to a MEASURED available-RAM
// budget (the mechanic's contended footprint) — distinct from MinRAMBytes, the coarse total-RAM
// TIER used at setup before any turn has run.
func (m ChatModel) EstimatedFootprintBytes() uint64 {
	return EstimatedFootprintForSize(m.GGUF.Size)
}

// FitsBudget reports whether the model's estimated footprint fits within availableBytes — a
// MEASURED available-RAM budget (e.g. the mechanic's contended footprint from turn diagnostics),
// as opposed to FitsRAM's total-RAM tier check. The floor always fits so a recommendation is
// always possible.
func (m ChatModel) FitsBudget(availableBytes uint64) bool {
	return m.EstimatedFootprintBytes() <= availableBytes || m.ID == chatModelCatalog[0].ID
}

// ChatModelFit is a catalog model annotated with its estimated footprint and whether it fits a
// given available-RAM budget — the shape the setup/mechanic surfaces render ("these fit; these
// are too large for how this box is actually used").
type ChatModelFit struct {
	Model     ChatModel
	Footprint uint64
	Fits      bool
}

// SelectChatModelForAvailableRAM returns the largest catalog model whose ESTIMATED FOOTPRINT
// fits within availableBytes (the measured/contended available RAM), falling back to the floor.
// It is the measured-footprint counterpart to SelectChatModelContended's total-RAM tier pick —
// the primitive the autonomic mechanic uses to right-size a model against how the box is
// ACTUALLY used, not its idle total. The catalog is size-ascending, so the last fitting entry is
// the largest (highest-capability) model that fits.
func SelectChatModelForAvailableRAM(availableBytes uint64) ChatModel {
	choice := chatModelCatalog[0]
	for _, m := range chatModelCatalog[1:] {
		if m.FitsBudget(availableBytes) {
			choice = m
		}
	}
	return choice
}

// RankChatModelsForBudget annotates every catalog model with its footprint and whether it fits
// availableBytes, floor first (size-ascending). The surfaces render it to show the fitting set
// and, advisory, the models too large for the measured budget.
func RankChatModelsForBudget(availableBytes uint64) []ChatModelFit {
	out := make([]ChatModelFit, 0, len(chatModelCatalog))
	for _, m := range chatModelCatalog {
		out = append(out, ChatModelFit{Model: m, Footprint: m.EstimatedFootprintBytes(), Fits: m.FitsBudget(availableBytes)})
	}
	return out
}

// SelectChatModel returns the largest catalog model whose MinRAMBytes fits the
// given total system RAM. It always returns a usable model: if the machine has
// less RAM than even the floor requires, or detection failed (totalRAMBytes == 0),
// it returns the floor — something runnable beats nothing, and the operator can
// still decline the suggestion.
func SelectChatModel(totalRAMBytes uint64) ChatModel {
	choice := chatModelCatalog[0]
	for _, m := range chatModelCatalog[1:] {
		if totalRAMBytes >= m.MinRAMBytes {
			choice = m
		}
	}
	return choice
}

// HostUsageProfile distinguishes a machine DEDICATED to the agent from one SHARED
// with the user's own apps. It drives how much RAM the bundled model may claim: a
// shared desktop must RESERVE headroom so a burst of user apps (browser, calls,
// work apps) does not push the model into swap, where inference stalls into
// timeouts (RCA: a 14B "fit" a 32GB box in isolation but swapped once ~9GB of app
// pile was live). The default-safe profile is SHARED.
type HostUsageProfile int

const (
	HostProfileShared    HostUsageProfile = iota // default-safe: reserve headroom for user apps
	HostProfileDedicated                         // framework + model only: the catalog MinRAM tiers already reserve
)

// Fraction of TOTAL RAM the model may fit within, per profile. DEDICATED uses the
// full total — the catalog MinRAM tiers are already conservative (the 14B's tier is
// 32GiB vs its ~11GiB resident), so a headless box that fits the tier won't swap.
// SHARED reserves ~40%, calibrated to the catalog: 0.6*32GiB = 19.2GiB clears the
// 7B's 16GiB tier but NOT the 14B's 32GiB tier, so a 32GB desktop selects the 7B
// instead of the 14B that swapped under a live app pile.
const (
	dedicatedHostRAMFraction = 1.0
	sharedHostRAMFraction    = 0.6
)

// contentionAwareRAM converts the host's TOTAL RAM into the RAM budget a chat model
// may fit within for the given usage profile. "Fit RAM" means the share usable
// under contention, not total idle RAM.
func contentionAwareRAM(totalRAMBytes uint64, profile HostUsageProfile) uint64 {
	frac := sharedHostRAMFraction
	if profile == HostProfileDedicated {
		frac = dedicatedHostRAMFraction
	}
	return uint64(float64(totalRAMBytes) * frac)
}

// SelectChatModelContended picks the largest catalog model that fits the host's
// CONTENTION-AWARE RAM budget (see contentionAwareRAM + HostUsageProfile) — the
// RAM-fit dimension that keeps the bundled default from swapping into timeouts on a
// shared desktop. SHARED is the safe default profile.
func SelectChatModelContended(totalRAMBytes uint64, profile HostUsageProfile) ChatModel {
	return SelectChatModel(contentionAwareRAM(totalRAMBytes, profile))
}

// SelectChatModelContendedWeighted is the setup pick: it fits the contention-aware RAM budget
// (from the resource-sharing answer -> profile) AND applies the quality-vs-speed weighting (from
// the preference answer). Among the models that fit how the box is actually used, a quality-leaning
// weight picks the largest fitting tier and a speed-leaning weight a smaller, faster one — so the
// two jargon-free setup levers jointly determine the recommendation.
func SelectChatModelContendedWeighted(totalRAMBytes uint64, profile HostUsageProfile, weights RoutingWeights) ChatModel {
	return SelectChatModelWeighted(contentionAwareRAM(totalRAMBytes, profile), weights)
}

// throughputContendedRAM converts total RAM into the budget the model auto-pick may fit
// within, applying the MORE CONSERVATIVE of two independent discounts: the contention headroom
// (don't swap under a shared desktop) and the backend throughput fraction (don't pick a model
// the backend can't run at interactive speed). It takes the min rather than the product so the
// two never double-discount into the floor: on a fast discrete GPU (throughput 1.0) it is
// exactly the existing contention budget (no regression); on a slow backend the throughput
// fraction caps it (an M4-base's Metal at 0.5 pins 16GB to the 8GB Phi tier regardless of the
// contention profile — Metal is prefill-bound whether or not the box is shared).
func throughputContendedRAM(totalRAMBytes uint64, profile HostUsageProfile, throughputFraction float64) uint64 {
	frac := sharedHostRAMFraction
	if profile == HostProfileDedicated {
		frac = dedicatedHostRAMFraction
	}
	if throughputFraction > 0 && throughputFraction < frac {
		frac = throughputFraction
	}
	return uint64(float64(totalRAMBytes) * frac)
}

// SelectChatModelContendedThroughput is the hardware-SPEED-aware pick used by the runtime
// hardware assessment: a model that merely FITS RAM is only auto-selected when the machine can
// run it at INTERACTIVE speed — the throughput signal the RAM tier alone lacked. Cross-platform
// measurement (2026-07-08): a discrete GPU (NVIDIA CUDA RTX 3080) runs the 7B at ~5-9s/turn ->
// fraction 1.0 (RAM is the real constraint, contention governs); an M4-base (Apple Metal, 16GB)
// runs the SAME 7B at ~50s/turn deadline-failing but Phi-3.5-mini at ~22s -> fraction ~0.5 pins
// 16GB to the 8GB Phi tier. Callers derive the fraction from hardware.BackendThroughputFraction.
func SelectChatModelContendedThroughput(totalRAMBytes uint64, profile HostUsageProfile, throughputFraction float64) ChatModel {
	return SelectChatModel(throughputContendedRAM(totalRAMBytes, profile, throughputFraction))
}

// SelectChatModelContendedWeightedThroughput is the SETUP pick: contention- + speed- + weight-
// aware. It fits the throughput-and-contention budget (above) and applies the operator's
// quality-vs-speed weighting.
func SelectChatModelContendedWeightedThroughput(totalRAMBytes uint64, profile HostUsageProfile, weights RoutingWeights, throughputFraction float64) ChatModel {
	return SelectChatModelWeighted(throughputContendedRAM(totalRAMBytes, profile, throughputFraction), weights)
}

// SelectChatModelWeighted recommends a curated chat tier for the given hardware, honoring
// the operator's metascore weights — that is the point of the weighting. Among the tiers
// that fit RAM it scores each by the real routing metascore using size-based priors: a
// larger tier means higher quality (efficacy) but slower (lower speed) and costlier
// compute. So the pick reflects the operator's quality-vs-efficiency weighting, not just
// "the biggest that fits". With the default (quality-weighted) profile this still selects
// the largest fitting tier; weighting speed/cost up shifts it toward a smaller one.
// Availability/locality/confidence are equal across local tiers and never differentiate the
// pick. Falls back to the hardware-max when there is no weighting signal or only one fits.
func SelectChatModelWeighted(totalRAMBytes uint64, weights RoutingWeights) ChatModel {
	var fitting []ChatModel
	for _, m := range chatModelCatalog {
		if totalRAMBytes >= m.MinRAMBytes {
			fitting = append(fitting, m)
		}
	}
	if len(fitting) == 0 {
		return chatModelCatalog[0]
	}
	// catalog is size-ascending, so the last fitting tier is the largest that fits.
	if len(fitting) == 1 || weights == (RoutingWeights{}) {
		return fitting[len(fitting)-1]
	}
	minSize, maxSize := fitting[0].GGUF.Size, fitting[len(fitting)-1].GGUF.Size
	minActive, maxActive := activeParamsRange(fitting)
	best, bestScore := fitting[len(fitting)-1], -1.0
	for _, m := range fitting {
		var sizeNorm float64
		if maxSize > minSize {
			sizeNorm = float64(m.GGUF.Size-minSize) / float64(maxSize-minSize)
		}
		// Speed is normalised over ACTIVE parameters, not file size. For every dense entry the two
		// are the same ordering, so this changes nothing for them; for a MoE it is the difference
		// between "largest file, therefore slowest" and the truth (#249).
		speedNorm := sizeNorm
		if a := activeParamsOf(m); a > 0 && maxActive > minActive {
			speedNorm = (a - minActive) / (maxActive - minActive)
		}
		p := ModelProfile{
			Quality:      sizeNorm,      // efficacy scales with total size
			Speed:        1 - speedNorm, // fewer ACTIVE params is faster
			Cost:         sizeNorm,      // larger models cost more compute; metascore uses (1-Cost)
			Availability: 1,
			Locality:     1,
			Confidence:   1,
		}
		if sc := p.MetascoreWith(weights); sc >= bestScore { // ties favor the larger (later) tier
			bestScore, best = sc, m
		}
	}
	return best
}

// activeParamsOf returns a model's active parameter count in billions, estimating it from the file
// size for dense entries that do not declare one.
//
// The dense estimate is deliberately crude (a Q4_K_M file is roughly 0.6 GB per billion parameters)
// because it only has to preserve the EXISTING ordering among dense tiers, which is by size. It is
// never used for a model that declares its active count.
func activeParamsOf(m ChatModel) float64 {
	if m.ActiveParamsBillions > 0 {
		return m.ActiveParamsBillions
	}
	if m.GGUF.Size <= 0 {
		return 0
	}
	return float64(m.GGUF.Size) / float64(GiB) / 0.6
}

// activeParamsRange returns the min and max active-parameter counts across the fitting set, used to
// normalise the speed axis.
func activeParamsRange(fitting []ChatModel) (minActive, maxActive float64) {
	for i, m := range fitting {
		a := activeParamsOf(m)
		if i == 0 || a < minActive {
			minActive = a
		}
		if i == 0 || a > maxActive {
			maxActive = a
		}
	}
	return minActive, maxActive
}
