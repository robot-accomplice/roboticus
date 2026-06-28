package configcmd

import (
	"bufio"
	"strings"
	"testing"

	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// When the hardware supports a model larger than the floor, the bootstrap prompt must
// OFFER the recommended model and HONOR the choice: 'r' installs the recommended spec,
// Enter keeps the fast floor default, 'n' declines. This is the install-side of the
// hardware-aware recommendation -- the user can opt up front, not only via the runtime
// nudge -- so the choice must map to the right spec, never silently install the wrong one.
func TestPromptLocalChatModel_OffersAndHonorsRecommended(t *testing.T) {
	floor := llm.FloorChatModel()
	rec := llm.SelectChatModel(64 * 1024 * 1024 * 1024) // 64 GB -> top tier, above the floor
	if rec.ID == floor.ID {
		t.Skip("single-tier catalog: no larger-than-floor recommendation to offer")
	}
	a := hardware.Assessment{RecommendedChatModel: rec}

	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("r\n")), a); got == nil || got.File != rec.GGUF.File {
		t.Fatalf("'r' must install the recommended model %q, got %+v", rec.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("\n")), a); got == nil || got.File != floor.GGUF.File {
		t.Fatalf("Enter must keep the floor default %q, got %+v", floor.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("n\n")), a); got != nil {
		t.Fatalf("'n' must decline (nil), got %+v", got)
	}
}

// On a low-RAM host the recommendation equals the floor, so the prompt collapses to the
// simple yes/no: Enter installs the floor, an explicit no declines.
func TestPromptLocalChatModel_FloorOnlyWhenRecommendationIsFloor(t *testing.T) {
	floor := llm.FloorChatModel()
	a := hardware.Assessment{RecommendedChatModel: floor}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("\n")), a); got == nil || got.File != floor.GGUF.File {
		t.Fatalf("Enter must install the floor %q, got %+v", floor.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("no\n")), a); got != nil {
		t.Fatalf("declining must return nil, got %+v", got)
	}
}
