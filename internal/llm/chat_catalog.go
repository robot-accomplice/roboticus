package llm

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
			File:     "Qwen2.5-1.5B-Instruct-Q4_K_M.gguf",
			SHA256:   "1adf0b11065d8ad2e8123ea110d1ec956dab4ab038eab665614adba04b6c3370",
			Size:     986048768,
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

// ChatModelByID looks up a catalog entry by its stable ID.
func ChatModelByID(id string) (ChatModel, bool) {
	for _, m := range chatModelCatalog {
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
	best, bestScore := fitting[len(fitting)-1], -1.0
	for _, m := range fitting {
		var sizeNorm float64
		if maxSize > minSize {
			sizeNorm = float64(m.GGUF.Size-minSize) / float64(maxSize-minSize)
		}
		p := ModelProfile{
			Quality:      sizeNorm,     // efficacy scales with size
			Speed:        1 - sizeNorm, // smaller models are faster
			Cost:         sizeNorm,     // larger models cost more compute; metascore uses (1-Cost)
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
