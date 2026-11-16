package llm

import "testing"

var evalCandidateIDs = []string{
	"llama-3.1-8b", "ministral-8b", "gemma-2-9b",
	// Falcon (TII), added 2026-11-16 on operator request.
	"falcon-h1r-7b", "falcon-h1-7b", "falcon-h1-3b",
	"falcon3-10b", "falcon3-7b", "falcon3-3b", "falcon3-mamba-7b",
}

// The model-eval wave swaps the bundled host to each candidate by ID (set_local_model /
// advisor -> ChatModelByID -> ProvisionGGUF). If an ID does not resolve, or its pin is
// incomplete, the swap cannot fetch+verify the GGUF and the candidate can't be exercised.
func TestChatModelByID_ResolvesEvalCandidates(t *testing.T) {
	for _, id := range evalCandidateIDs {
		m, ok := ChatModelByID(id)
		if !ok {
			t.Fatalf("eval candidate %q is not resolvable by ID (swap path can't provision it)", id)
		}
		if m.GGUF.Repo == "" || m.GGUF.Revision == "" || m.GGUF.File == "" || m.GGUF.SHA256 == "" || m.GGUF.Size == 0 {
			t.Fatalf("eval candidate %q has an incomplete pin (not reproducibly provisionable): %+v", id, m.GGUF)
		}
	}
}

// Eval candidates are provisionable-by-ID but MUST stay out of the hardware auto-pick:
// they are unvalidated by this eval and carry non-Apache/MIT licenses (Ministral is
// non-commercial), so they cannot become the cold-start/bundled default by RAM accident.
// This guards against a future refactor folding chatModelEvalCandidates into the catalog.
func TestSelectChatModel_ExcludesEvalCandidates(t *testing.T) {
	candidate := map[string]bool{}
	for _, id := range evalCandidateIDs {
		candidate[id] = true
	}
	for _, ram := range []uint64{0, 8 * GiB, 16 * GiB, 24 * GiB, 32 * GiB, 64 * GiB, 128 * GiB} {
		if got := SelectChatModel(ram); candidate[got.ID] {
			t.Fatalf("SelectChatModel(%d) = %q, an eval candidate; the auto-pick must stay a curated tier", ram, got.ID)
		}
		if got := SelectChatModelWeighted(ram, RoutingWeights{}); candidate[got.ID] {
			t.Fatalf("SelectChatModelWeighted(%d) = %q, an eval candidate; the auto-pick must stay a curated tier", ram, got.ID)
		}
	}
}
