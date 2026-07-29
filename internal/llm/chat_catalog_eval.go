// Code organization: part of package llm, split from chat_catalog.go (~500-line cap).
//
// The EVAL CANDIDATES: SHA-pinned models provisionable by ID for comparative measurement, kept
// apart from the hardware-tier catalog they must not leak into. A model lands here when the
// question about it is "is it actually better", which the exercise harness answers, rather than
// "does it fit this host", which the tier list answers.

package llm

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
