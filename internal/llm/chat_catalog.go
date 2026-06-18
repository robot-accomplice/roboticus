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
	// Label is the human-facing name shown in the setup suggestion, including the
	// license (e.g. "Qwen2.5 7B Instruct (Apache-2.0)").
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
