package mechanic

import (
	"fmt"
	"sort"

	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

// modelFitMinSamples is the minimum number of recent available-RAM samples required before the
// mechanic concludes a model-fit issue — a single spike is not a trend.
const modelFitMinSamples = 3

// modelFitDownsizeReason is the stable reason code for the oversized-model conclusion.
const modelFitDownsizeReason = "local_model_oversized_for_host"

// ModelFitRecommendation is the mechanic's CONCLUDE + RECOMMEND output for local model sizing:
// switch the pinned model to one whose footprint fits the MEASURED available RAM. Advisory
// (the switch is a multi-GB download + restart done via the Models UX, not an autonomic write).
type ModelFitRecommendation struct {
	Conclusion       string
	ReasonCode       string
	Evidence         string
	CurrentLabel     string
	RecommendedID    string
	RecommendedLabel string
}

// concludeModelFit compares the pinned model's footprint to the MEASURED available RAM. When the
// model no longer fits (swapping risk that stalls turns into timeouts — the documented prod
// failure), it recommends the largest catalog model that DOES fit the measured RAM. It never
// recommends UPGRADING to a larger model: the everyday-assistant goal favors speed, and an
// operator who deliberately picked a smaller model must not be nagged toward a slower one
// (advise-not-parent). nil when the current model fits or nothing smaller helps.
func concludeModelFit(currentFootprint uint64, currentLabel string, medianAvailable uint64, currentIsMoE bool) *ModelFitRecommendation {
	if currentFootprint == 0 || medianAvailable == 0 {
		return nil
	}
	// A mixture-of-experts model's footprint CANNOT be derived from its file size, so this
	// comparison has nothing to stand on and must not produce advice.
	//
	// The estimate is file size times a runtime-overhead ratio, which is right for a dense model
	// because every weight is touched on every token. A MoE routes each token through a fraction
	// of its experts, and llama.cpp maps the file rather than reading it, so the pages that stay
	// resident are the ones actually used. Qwen3-30B-A3B is 17.3 GB on disk and runs ~3B active.
	// Sizing it by the file makes it look like it needs ~20 GB, which on a contended host reads
	// as "does not fit" and produces a confident recommendation to abandon a model that is very
	// likely fine, and measurably faster than the alternatives (it already outruns the 4.4 GB 7B).
	//
	// Silence is the honest answer until the footprint is MEASURED rather than derived. The
	// resource snapshots recorded per exercise row are the material for that; the estimate is not.
	if currentIsMoE {
		return nil
	}
	if currentFootprint <= medianAvailable {
		return nil // fits the measured RAM — right-sized (or smaller by choice; never nag up).
	}
	rec := llm.SelectChatModelForAvailableRAM(medianAvailable)
	if rec.EstimatedFootprintBytes() >= currentFootprint {
		return nil // the best-fitting catalog model is not actually smaller — nothing to gain.
	}
	return &ModelFitRecommendation{
		Conclusion:    "the pinned local model is larger than this host's measured available RAM; it risks swapping into timeouts",
		ReasonCode:    modelFitDownsizeReason,
		Evidence:      fmt.Sprintf("model footprint ~%s > measured available ~%s; %s (~%s) fits", humanGB(currentFootprint), humanGB(medianAvailable), rec.ID, humanGB(rec.EstimatedFootprintBytes())),
		CurrentLabel:  currentLabel,
		RecommendedID: rec.ID, RecommendedLabel: rec.Label,
	}
}

// medianAvailableBytes returns the median effective available RAM across the parsed snapshots,
// or 0 when fewer than modelFitMinSamples carry a value. The median (not the min) resists a
// single spike while still reflecting sustained contention.
//
// When the host is NOT actively paging (SwapUsedPercent <= ContendedSwapPercent), the resident
// RSS of the already-loaded local inference server (llama-server / ollama) is added back to
// MemoryAvailableBytes (capped at MemoryTotalBytes). Otherwise, vm.Available alone double-counts
// the currently loaded model and falsely reports that a resident model does not fit in RAM.
func medianAvailableBytes(snaps []hostresources.Snapshot) uint64 {
	vals := make([]uint64, 0, len(snaps))
	for _, s := range snaps {
		if s.MemoryAvailableBytes == 0 {
			continue
		}
		avail := s.MemoryAvailableBytes
		if s.SwapUsedPercent <= hostresources.ContendedSwapPercent {
			resident := s.LocalModelRSSBytes + s.OllamaRSSBytes
			if resident > 0 {
				avail += resident
				if s.MemoryTotalBytes > 0 && avail > s.MemoryTotalBytes {
					avail = s.MemoryTotalBytes
				}
			}
		}
		vals = append(vals, avail)
	}
	if len(vals) < modelFitMinSamples {
		return 0
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	return vals[len(vals)/2]
}

// humanGB renders bytes as a GB string for operator-facing evidence.
func humanGB(b uint64) string {
	return fmt.Sprintf("%.1fGB", float64(b)/float64(1<<30))
}
