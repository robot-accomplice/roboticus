package tools

import (
	"encoding/json"
	"testing"
)

// FuzzWebSourceFingerprint guards the cross-turn nav-loop defense: the agent
// remembers permanently-failed web sources by their WebSourceFingerprint, so if
// trivial URL mutations produced different fingerprints the model could evade
// suppression and re-loop on a dead source every turn (the MeteoSwiss
// springfield.html failure mode). This soak asserts the normalization invariants hold
// across arbitrary inputs, not just the curated example URLs:
//
//   - idempotence: fingerprinting an already-normalized source is a no-op;
//   - trivial-variant collapse: adding a fragment, trailing slashes, or
//     surrounding whitespace never changes the fingerprint.
//
// Case-collapse is covered by the deterministic example test (ToLower/ToUpper
// round-trips are not unicode-safe under arbitrary fuzz input, so they are not
// asserted here).
func FuzzWebSourceFingerprint(f *testing.F) {
	for _, seed := range []string{
		"https://www.meteoswiss.admin.ch/springfield.html",
		"http://example.com/a/b?q=1",
		"https://host/path/",
		"springfield weather forecast",
		"https://x/y#already-has-fragment",
	} {
		f.Add(seed)
	}

	argsFor := func(t *testing.T, source string) string {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"url": source})
		if err != nil {
			t.Fatalf("marshal args for %q: %v", source, err)
		}
		return string(raw)
	}

	f.Fuzz(func(t *testing.T, source string) {
		base, ok := WebSourceFingerprint("http_fetch", argsFor(t, source))
		if !ok {
			// No extractable source (empty/whitespace-only) — nothing to suppress.
			return
		}

		// Idempotence: a normalized fingerprint, fed back as a source, is stable.
		// If this regresses, repeated suppression bookkeeping would drift.
		if again, ok := WebSourceFingerprint("http_fetch", argsFor(t, base)); !ok || again != base {
			t.Fatalf("fingerprint not idempotent: f(%q)=%q, f(f)=%q ok=%v", source, base, again, ok)
		}

		// Trivial mutations a looping model might emit must collapse to the same
		// fingerprint, or cross-turn suppression is evadable.
		variants := map[string]string{
			"fragment":       source + "#section",
			"trailing-slash": source + "/",
			"many-slashes":   source + "///",
			"surround-space": "  " + source + "\t ",
			"slash+fragment": source + "/#top",
			"space+fragment": " " + source + "#x ",
		}
		for label, v := range variants {
			got, ok := WebSourceFingerprint("http_fetch", argsFor(t, v))
			if !ok {
				t.Fatalf("variant %s of %q lost its fingerprint", label, source)
			}
			if got != base {
				t.Fatalf("variant %s of %q evaded suppression: got %q, want %q", label, source, got, base)
			}
		}
	})
}
