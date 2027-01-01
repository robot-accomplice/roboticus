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
	// It exists because footprint and speed are different axes and a MoE separates them (KOP-18 (#249)). The
	// selector's prior is "bigger file = slower", which is true of dense models and wrong for a MoE:
	// Qwen3-30B-A3B is 17.3 GB on disk yet measurably outruns the 4.4 GB 7B (23.9 vs 12.5 tok/s on
	// the M4/32GB host), because only ~3B of its 30B parameters run per token. Without this field,
	// adding the MoE to the catalog would rank it as the slowest option available.
	//
	// The MoE now IS in chatModelCatalog (qwen3-30b-a3b), so this field is set on that entry and the
	// KOP-18 (#249) speed ranking finally reaches a real subject. It is a mixture-of-experts marker as well as
	// a speed input: isMoE() keys off it, because the MoE's speed advantage is real only where its
	// full weights are resident in fast shared memory (Metal/Vulkan-iGPU/CPU). See eligibleForBackend.
	ActiveParamsBillions float64
}

// chatModelCatalog is ordered ascending by MinRAMBytes (floor first). SelectChatModel
// relies on that ordering.
var chatModelCatalog = []ChatModel{
	{
		// THE FLOOR IS A 3B, and 3B is the absolute floor for every activity on this hardware and
		// likely any other (operator, 2026-08-13). The 1.5B held this slot and was measured unfit
		// in five independent places recorded in this repo: 0/3 on multi-step tool turns (the
		// evaluation directly below this catalog's sibling list), 23 of 23 broken verdict contracts
		// as an answer judge (measured by the since-deleted grounding judge), "roboricus" when
		// asked its own name (chat_sidecar.go), and as a self-judging primary it rejects
		// correct answers incoherently
		// and churns the loop (recorded in testdata/soak/baseline.toml).
		//
		// That mattered because the floor is not a theoretical entry. It is what the provisioner
		// installs as the bootstrap, what SelectChatModel falls back to (the floor always "fits"),
		// and what config repair HEALS a stale bundled pin onto via BundledChatCanonicalPrimary --
		// so a real install could be actively moved onto a model measured 0/3.
		//
		// The 3B was already validated (2026-07-07, M4-base + LittleLamb) as the capability/speed
		// sweet spot for local tool-use at 3/3, and was kept out of this catalog ONLY because its
		// licence is non-commercial. Model licence is irrelevant to model choice here by standing
		// operator direction, and Release Truth already records that same argument as VOID where it
		// appeared in a blocker. So the exclusion never had a live rationale.
		//
		// THE TIER TRAVELS WITH THE WEIGHTS, not with the catalog slot. 4GiB was the retired
		// 1.5B's tier and the promotion inherited it, which left the same GGUF -- same repo,
		// revision, sha256 and size -- claiming 4GiB here and 8GiB where it sat as an eval
		// candidate. 8GiB is the honest number and the one already recorded for these weights:
		// it puts the entry at 3.6x its ~2.4GB resident footprint, inside the 2.9-3.1x band every
		// other dense tier sits in, where 4GiB was 1.78x and left a 4GiB shared host a 2.4GiB
		// budget for a 2.25GiB resident model. Sharing phi-3.5-mini's 8GiB tier is fine: the
		// catalog is non-decreasing, not strictly ascending, and the floor is always eligible
		// regardless of tier, so nothing about the fallback or the bootstrap changes.
		ID:          "qwen2.5-3b",
		Label:       "Qwen2.5 3B Instruct",
		MinRAMBytes: 8 * GiB,
		GGUF: GGUFSpec{
			Repo:     "bartowski/Qwen2.5-3B-Instruct-GGUF",
			Revision: "f302c64a2269a69fb27b2f9473b362f5bb8e78d8",
			// The floor's filename is declared in core, not here: core cannot import llm, and
			// config repair heals stale bundled routing pins onto a route naming THIS file. One
			// declaration means changing the floor cannot leave config repair healing installs
			// onto a GGUF the catalog no longer references.
			File:   core.BundledChatFloorGGUFFile,
			SHA256: "9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94",
			Size:   1929903264,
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
	{
		// A mixture-of-experts: 30B total weights but only ~3B active per token, so it OUTRUNS
		// every dense entry (23.9 tok/s on the M4/32GB host vs 12.5 for the 7B and 6.5 for the
		// 14B) while carrying a 30B model's quality. It shares the 14B's 32GiB RAM TIER because
		// its 18.75GB steady resident footprint needs the same class of box to fit, but it is a
		// far better use of that box. ActiveParamsBillions makes the KOP-18 (#249) speed axis rank it by
		// its active params, not its file size. It is auto-selected only on a shared-memory
		// backend (fraction < 1.0), where its full weights sit in the fast pool its measured speed
		// depends on; on a discrete GPU the dense pick stands (eligibleForBackend). Pin sourced
		// from the soak baseline (testdata/soak/baseline.toml), the same digest the release soaks.
		ID:                   "qwen3-30b-a3b",
		Label:                "Qwen3 30B-A3B Instruct 2507 (Apache-2.0)",
		MinRAMBytes:          32 * GiB,
		ActiveParamsBillions: 3,
		GGUF: GGUFSpec{
			Repo:     "unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF",
			Revision: "eea7b2be5805a5f151f8847ede8e5f9a9284bf77",
			File:     "Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf",
			SHA256:   "6c997b8af17debdfb01d890214400ccbab00db6acc0ba8da5de1cc906c4774d0",
			Size:     18556686752,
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

// isMoE reports whether this entry is a mixture-of-experts model -- one that declares fewer
// active parameters than its file size implies. It is the marker the backend-aware auto-pick
// keys off: a MoE's speed advantage holds only where its full weights are resident in fast
// shared memory, so it is auto-selected differently from a dense model of the same footprint.
func (m ChatModel) isMoE() bool { return m.ActiveParamsBillions > 0 }

// denseChatModels is the catalog restricted to dense entries, floor first. The backend-UNAWARE
// selectors (the coarse RAM-tier picks) use it so a MoE is never auto-selected without a
// backend confirmation that its shared-memory speed profile actually applies -- a MoE shares a
// dense model's RAM tier but not its speed characteristics, and only eligibleForBackend, which
// knows the backend, may reason about that difference. The floor is always dense, so the slice
// is never empty.
func denseChatModels() []ChatModel {
	out := make([]ChatModel, 0, len(chatModelCatalog))
	for _, m := range chatModelCatalog {
		if !m.isMoE() {
			out = append(out, m)
		}
	}
	return out
}

// SelectChatModel returns the largest DENSE catalog model whose MinRAMBytes fits the given total
// system RAM. It always returns a usable model: if the machine has less RAM than even the floor
// requires, or detection failed (totalRAMBytes == 0), it returns the floor -- something runnable
// beats nothing, and the operator can still decline the suggestion.
//
// It is dense-only by design: this is the backend-UNAWARE tier primitive, and a MoE's suitability
// depends on the backend (see eligibleForBackend), so a MoE is auto-selected only through the
// throughput-aware selectors that know the backend.
func SelectChatModel(totalRAMBytes uint64) ChatModel {
	dense := denseChatModels()
	choice := dense[0]
	for _, m := range dense[1:] {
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

// The hardware-SPEED-aware picks (SelectChatModelContendedThroughput and its weighted sibling)
// live in chat_catalog_backend_select.go: they are where the backend fraction enters and the
// only place a MoE may be auto-selected.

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
	return selectWeightedFrom(fittingModels(denseChatModels(), totalRAMBytes), weights)
}

// fittingModels filters pool to the entries whose MinRAMBytes tier is met by budget, preserving
// pool's (size-ascending) order. pool is a catalog view -- denseChatModels() for the backend-unaware
// weighted pick, or the eligible set for the backend-aware one.
func fittingModels(pool []ChatModel, budget uint64) []ChatModel {
	out := make([]ChatModel, 0, len(pool))
	for _, m := range pool {
		if budget >= m.MinRAMBytes {
			out = append(out, m)
		}
	}
	return out
}

// selectWeightedFrom scores an already-fit, size-ascending candidate set by the routing metascore
// and returns the winner, falling back to the floor when nothing fits. Extracted so the
// backend-aware setup pick can score the eligible-on-this-backend set (which may include a MoE)
// through the exact same KOP-18 (#249) speed-by-active-params logic the RAM-tier pick uses.
func selectWeightedFrom(fitting []ChatModel, weights RoutingWeights) ChatModel {
	if len(fitting) == 0 {
		return chatModelCatalog[0]
	}
	// candidates are size-ascending, so the last is the largest that fits.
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
		// between "largest file, therefore slowest" and the truth (KOP-18 (#249)).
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
