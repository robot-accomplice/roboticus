// Code organization: part of package llm, split from chat_catalog.go (~500-line cap).
//
// The BACKEND-AWARE auto-pick. chat_catalog.go holds the backend-UNAWARE RAM-tier primitives
// (dense-only by construction). This file is the only place the backend's throughput fraction
// enters the selection, and therefore the only place a mixture-of-experts model may be
// auto-selected: a MoE's speed advantage is real only where its full weights sit in fast shared
// memory, which the fraction is what tells us.

package llm

// eligibleForBackend returns the catalog entries that both FIT the host's contention-aware RAM
// budget AND run at interactive speed on the given backend, floor first (size-ascending). It is
// the candidate set the backend-aware picks choose from.
//
// The two axes are kept separate, which is what makes it MoE-correct:
//
//   - FIT is a pure RAM question, so it uses the model's real resident footprint (MinRAMBytes)
//     against the contention budget. A MoE's 18.75GB is real and must fit; on a shared box its
//     tier exceeds the reserved budget and it is (correctly) excluded, exactly like a dense model
//     of the same footprint.
//
//   - SPEED is where dense and MoE diverge. A dense model is fast enough only if its tier fits the
//     throughput budget (total * fraction) -- the existing, unchanged rule. A MoE's speed is set by
//     its few ACTIVE params, not its file size, but that only holds where its full weights are
//     resident in the fast shared pool the compute reads from: Apple unified memory, an iGPU's
//     shared RAM, or plain system RAM on CPU -- precisely the backends whose fraction is < 1.0. On a
//     discrete NVIDIA/AMD GPU (fraction 1.0) VRAM is separate and may not hold the MoE's footprint,
//     and its profile there is unmeasured, so the MoE is skipped and the dense pick stands.
//
// The floor is always eligible so a recommendation is always possible.
func eligibleForBackend(totalRAMBytes uint64, profile HostUsageProfile, throughputFraction float64) []ChatModel {
	fitBudget := contentionAwareRAM(totalRAMBytes, profile)
	speedBudget := uint64(float64(totalRAMBytes) * throughputFraction)
	sharedMemory := throughputFraction > 0 && throughputFraction < 1.0
	floorID := chatModelCatalog[0].ID

	out := make([]ChatModel, 0, len(chatModelCatalog))
	for _, m := range chatModelCatalog {
		isFloor := m.ID == floorID
		if m.MinRAMBytes > fitBudget && !isFloor {
			continue // does not fit RAM
		}
		if m.isMoE() {
			if !sharedMemory {
				continue // discrete GPU: keep the dense pick (see doc comment)
			}
			// shared-memory backend: exempt from the dense throughput cap -- its speed is its
			// active params, and its weights are resident in the fast pool.
		} else if m.MinRAMBytes > speedBudget && !isFloor {
			continue // dense: backend cannot run this tier at interactive speed
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		out = append(out, chatModelCatalog[0])
	}
	return out
}

// SelectChatModelContendedThroughput is the hardware-SPEED-aware pick used by the runtime hardware
// assessment: a model that merely FITS RAM is auto-selected only when the machine can run it at
// INTERACTIVE speed -- the throughput signal the RAM tier alone lacked. Cross-platform measurement
// (2026-07-08): a discrete GPU (NVIDIA CUDA RTX 3080) runs the 7B at ~5-9s/turn -> fraction 1.0 (RAM
// is the real constraint, contention governs); an M4-base (Apple Metal, 16GB) runs the SAME 7B at
// ~50s/turn deadline-failing but Phi-3.5-mini at ~22s -> fraction ~0.5 pins 16GB to the 8GB Phi tier.
// The MoE (measured 23.9 tok/s on the M4/32GB host) is reached here on a shared-memory backend where
// the dense throughput cap would otherwise wrongly exclude it. Callers derive the fraction from
// hardware.BackendThroughputFraction.
func SelectChatModelContendedThroughput(totalRAMBytes uint64, profile HostUsageProfile, throughputFraction float64) ChatModel {
	eligible := eligibleForBackend(totalRAMBytes, profile, throughputFraction)
	// size-ascending, so the last eligible entry is the largest that both fits and runs fast.
	return eligible[len(eligible)-1]
}

// SelectChatModelContendedWeightedThroughput is the SETUP pick: contention- + speed- + weight-aware.
// It scores the models eligible on this backend by the operator's quality-vs-speed weighting, so on
// a shared-memory box a quality preference reaches the MoE (largest total size, fastest active-param
// speed) while a speed preference still favours it, and on a discrete GPU the dense set is scored
// exactly as before.
func SelectChatModelContendedWeightedThroughput(totalRAMBytes uint64, profile HostUsageProfile, weights RoutingWeights, throughputFraction float64) ChatModel {
	return selectWeightedFrom(eligibleForBackend(totalRAMBytes, profile, throughputFraction), weights)
}
