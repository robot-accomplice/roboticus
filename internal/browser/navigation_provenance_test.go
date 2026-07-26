package browser

import (
	"encoding/json"
	"testing"
)

func TestNormalizeURL(t *testing.T) {
	cases := []struct{ in, want string }{
		// Mixed case on the host is deliberate: NormalizeURL must lower-case the host, and an
		// all-lowercase input would let a regression through unnoticed.
		{"https://www.EXAMPLE-TARGET.test/en/listings/", "https://www.example-target.test/en/listings"},
		{"https://www.example-target.test/en/listings/?term=x#frag", "https://www.example-target.test/en/listings?term=x"},
		{"https://example-filing.test/", "https://example-filing.test/"},
		{"/relative/path", ""},
		{"not a url", ""},
	}
	for _, c := range cases {
		if got := NormalizeURL(c.in); got != c.want {
			t.Errorf("NormalizeURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestAllowNavigate_ReadFirstContract is the core RCA fix: after entering a site, a FABRICATED deep URL
// (the recurring model failure) is refused, while the first entry and any observed link pass.
func TestAllowNavigate_ReadFirstContract(t *testing.T) {
	p := newNavProvenance()

	// First entry to a site origin is always allowed (the agent must be able to open a site).
	if !p.allowNavigate("https://www.example-target.test/en/") {
		t.Fatal("first entry to a new site must be allowed")
	}
	// A fabricated deep URL on the SAME site the agent never observed must be refused.
	if p.allowNavigate("https://www.example-target.test/en/listings/?term=Example+Term") {
		t.Fatal("fabricated deep URL (never observed) must be refused after site entry")
	}
	// A different site's first entry is still allowed (multi-site workflows: example-target.test + example-filing.test).
	if !p.allowNavigate("https://example-filing.test/en/") {
		t.Fatal("first entry to a second site must be allowed")
	}

	// After the agent READS a page, every link it saw becomes navigable.
	read, _ := json.Marshal(map[string]any{
		"result": map[string]any{"value": map[string]any{
			"url":      "https://www.example-target.test/en/",
			"elements": []map[string]any{{"href": "https://www.example-target.test/en/listings/?term=Example+Term"}},
		}},
	})
	p.recordFromReadResult(read)
	if !p.allowNavigate("https://www.example-target.test/en/listings/?term=Example+Term") {
		t.Fatal("a URL observed as a link on a read page must be navigable")
	}
}

// TestAllowNavigate_RelativeNotBlockedHere proves the provenance check does not block an unparseable or
// relative URL — the scheme validator owns those, and blocking here would be wrong.
func TestAllowNavigate_RelativeNotBlockedHere(t *testing.T) {
	p := newNavProvenance()
	p.allowNavigate("https://a.com/") // enter a.com
	if !p.allowNavigate("/some/path") {
		t.Fatal("relative URL must not be blocked by the provenance check")
	}
}

// TestNavProvenance_CurrentRefs locks Phase 1 of ref-space shaping: the live ref set from the latest
// read is retained (so the actuation decode can be constrained to it) and cleared on a hard nav (the
// prior page's refs are gone). A ref outside this set is a fabrication the shaping must make
// unrepresentable.
func TestNavProvenance_CurrentRefs(t *testing.T) {
	p := newNavProvenance()
	if p.refs() != nil {
		t.Fatalf("no refs before any read, got %v", p.refs())
	}
	data := json.RawMessage(`{"result":{"value":{"url":"https://x.com","elements":[{"ref":"e0","href":"https://x.com/a"},{"ref":"e1"},{"ref":"e2","href":"https://x.com/b"}]}}}`)
	p.recordFromReadResult(data)
	if got := p.refs(); len(got) != 3 || got[0] != "e0" || got[1] != "e1" || got[2] != "e2" {
		t.Fatalf("live ref set = %v, want [e0 e1 e2]", got)
	}
	p.clearReadStamped()
	if p.refs() != nil {
		t.Fatalf("hard nav must clear the live ref set, got %v", p.refs())
	}
}
