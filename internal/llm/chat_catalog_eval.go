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

	// Falcon (TII), added 2026-11-16 on operator request: every Falcon chat model with an
	// official tiiuae GGUF that fits a 16 GiB host at Q4_K_M and meets the 3B floor. All carry
	// the TII Falcon License (custom, not Apache/MIT), so none may enter chatModelCatalog
	// without an explicit operator licence decision. llama.cpp b9632 (LlamaCppReleaseTag)
	// registers the falcon-h1 and mamba architectures; Falcon3 uses the llama architecture.
	// Each chat template must still pass the sidecar's chat-template validation gate on first
	// provision. Left out: H1-34B (20.3 GB Q4_K_M; only lossy ternary quants fit), Falcon-E and
	// the Falcon3 1.58-bit repos (BitNet i2_s, not mainline llama.cpp), H1 0.5B/1.5B, Falcon3-1B
	// and the Tiny models (below the 3B floor), falcon-mamba-7b (superseded by Falcon3-Mamba).
	{
		// Reasoning model (H1R). Its value is the efficacy side of the eval; expect long
		// reasoning output, so measure it with the same thinking-off discipline as Qwen3.6.
		ID:          "falcon-h1r-7b",
		Label:       "Falcon H1R 7B (TII Falcon License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon-H1R-7B-GGUF",
			Revision: "2dc053e015a9e3c5b954aa81e00aaed24bef830f",
			File:     "Falcon-H1R-7B-Q4_K_M.gguf",
			SHA256:   "88c23612111f9c4f5476177d09ec5556c0f8df44e7cefaf711ebb3b3989db654",
			Size:     4598343712,
		},
	},
	{
		ID:          "falcon-h1-7b",
		Label:       "Falcon H1 7B Instruct (TII Falcon License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon-H1-7B-Instruct-GGUF",
			Revision: "058c8c8f08e57da131ba5f070f9ff1280d141c39",
			File:     "Falcon-H1-7B-Instruct-Q4_K_M.gguf",
			SHA256:   "145def0b4cd36500bf538ed7ac895b5c1851e02e802b2d1c12ffa6afdbaff25d",
			Size:     4598344960,
		},
	},
	{
		ID:          "falcon-h1-3b",
		Label:       "Falcon H1 3B Instruct (TII Falcon License)",
		MinRAMBytes: 8 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon-H1-3B-Instruct-GGUF",
			Revision: "18cc9812739f6040f795ddf9d92c9da9a8551572",
			File:     "Falcon-H1-3B-Instruct-Q4_K_M.gguf",
			SHA256:   "1926265eab19b0e47f0c2739e499a18e388373a616d71a218b924d5b95bdf702",
			Size:     1888612384,
		},
	},
	{
		ID:          "falcon3-10b",
		Label:       "Falcon3 10B Instruct (TII Falcon License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon3-10B-Instruct-GGUF",
			Revision: "0072d525c72df8cbb1af9561672da481bd9e5595",
			File:     "Falcon3-10B-Instruct-q4_k_m.gguf",
			SHA256:   "0025e285ea335c7eb8abafd85f83105f0023f87aab17b4f593cb3c1703634239",
			Size:     6287521408,
		},
	},
	{
		ID:          "falcon3-7b",
		Label:       "Falcon3 7B Instruct (TII Falcon License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon3-7B-Instruct-GGUF",
			Revision: "b5eb297a52350fa68f8b88be3ce16a57578ba114",
			File:     "Falcon3-7B-Instruct-q4_k_m.gguf",
			SHA256:   "17bc6e769a4248acd25fd7df934c8fa2c255c85dee88ec10a03d8655a7310cf3",
			Size:     4569726368,
		},
	},
	{
		ID:          "falcon3-3b",
		Label:       "Falcon3 3B Instruct (TII Falcon License)",
		MinRAMBytes: 8 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon3-3B-Instruct-GGUF",
			Revision: "142f28a7f0ec90e701157ec3c4e9842e9471dfcd",
			File:     "Falcon3-3B-Instruct-q4_k_m.gguf",
			SHA256:   "ac9bc2edb58a961f77db11ae89e7f23b610d8b15c2ef603d1e7cb390c50d1aad",
			Size:     2005684448,
		},
	},
	{
		// Pure state-space model. Its q4_k_m file is the same size as q4_0 but a different
		// hash: Mamba tensor shapes do not fit the K-quant blocks, so most tensors fall back.
		ID:          "falcon3-mamba-7b",
		Label:       "Falcon3 Mamba 7B Instruct (TII Falcon License)",
		MinRAMBytes: 16 * GiB,
		GGUF: GGUFSpec{
			Repo:     "tiiuae/Falcon3-Mamba-7B-Instruct-GGUF",
			Revision: "6050b591af5bfed792969b0c5a43a036d4c0f486",
			File:     "Falcon3-Mamba-7B-Instruct-q4_k_m.gguf",
			SHA256:   "6abfc651ba7e565aa3b3c74759546e268a98918dfc2fb91e3d9dccf1130dff45",
			Size:     4204230368,
		},
	},
}
