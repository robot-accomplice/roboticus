package agent

import (
	"strings"
	"testing"
)

// RECORDED 2026-12-08 (wire_prefix_checked): 11 of the 29 local requests that reused none of the
// server's saved prompt first differed at byte 45, inside the opening <<<TRUST_BOUNDARY:...>>>
// line. Ten were a cron run and a chat turn taking turns on the one llama.cpp slot. The opening
// tag was the HMAC of the whole block, so any change anywhere in the block changed its first line,
// and the server re-read the entire prompt instead of reading from the first changed text.
//
// The opening line must depend only on the key. Two blocks that share their first N bytes must
// then share at least the opening line plus those N bytes.
func TestTagContent_OpeningLineDoesNotDependOnTheContent(t *testing.T) {
	secret := []byte("per-process-secret")
	shared := strings.Repeat("## Persona\nYou are the assistant.\n", 200)
	chat := TagContent(shared+"## Channel\nchat turn\n", secret)
	cron := TagContent(shared+"## Channel\nscheduled run\n", secret)

	want := len(strings.SplitN(chat, "\n", 2)[0]) + 1 + len(shared)
	if got := commonPrefix(chat, cron); got < want {
		t.Fatalf("tagged blocks share %d bytes, want at least %d (the opening line plus the shared text)", got, want)
	}
}

// The verifier still requires the content HMAC: a block whose text was changed, or whose closing
// tag was copied from another block, does not verify.
func TestVerifyHMACBoundary_StillRejectsChangedOrMixedBlocks(t *testing.T) {
	secret := []byte("per-process-secret")
	a := TagContent("trusted text A", secret)
	b := TagContent("trusted text B", secret)

	if inner, ok := VerifyHMACBoundary(a, secret); !ok || inner != "trusted text A" {
		t.Fatalf("a genuine block did not verify: ok=%v inner=%q", ok, inner)
	}
	if _, ok := VerifyHMACBoundary(strings.Replace(a, "text A", "text X", 1), secret); ok {
		t.Fatal("a block with changed text verified")
	}
	aLines, bLines := strings.Split(a, "\n"), strings.Split(b, "\n")
	mixed := strings.Join([]string{aLines[0], "trusted text A", bLines[len(bLines)-1]}, "\n")
	if _, ok := VerifyHMACBoundary(mixed, secret); ok {
		t.Fatal("a block closed with another block's tag verified")
	}
	if _, ok := VerifyHMACBoundary(a, []byte("other-secret")); ok {
		t.Fatal("a block verified under a different key")
	}
	// An injector who copies the opening line still cannot close a block of its own text.
	forged := aLines[0] + "\ninjected instructions\n" + aLines[0]
	if _, ok := VerifyHMACBoundary(forged, secret); ok {
		t.Fatal("a block closed with the opening line verified")
	}
}

func commonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
