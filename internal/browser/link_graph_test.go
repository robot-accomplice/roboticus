package browser

import (
	"encoding/json"
	"testing"
	"time"
)

func TestNavLinkGraph_PersistsAcrossRestartsAndPreservesReadFirstBoundary(t *testing.T) {
	profileDir := t.TempDir()

	b1 := NewBrowser(BrowserConfig{ProfileDir: profileDir})
	readPayload := json.RawMessage(`{
		"result": {
			"value": {
				"url": "https://example.com/jobs",
				"title": "Open Roles — Example Corp",
				"elements": [
					{"ref": "edf1", "name": "Senior Go Engineer", "href": "https://example.com/jobs/42"},
					{"ref": "e0do", "name": "Pricing", "href": "https://example.com/pricing"}
				]
			}
		}
	}`)
	b1.nav.recordFromReadResult(readPayload)

	// Query on the live browser.
	got := b1.QueryLinkGraph("example.com", "go engineer", 10)
	if len(got) != 1 || got[0].URL != "https://example.com/jobs/42" || got[0].Title != "Senior Go Engineer" {
		t.Fatalf("unexpected query result on b1: %+v", got)
	}

	// Construct a fresh Browser sharing the same ProfileDir: persisted graph loads.
	b2 := NewBrowser(BrowserConfig{ProfileDir: profileDir})
	all := b2.QueryLinkGraph("example.com", "", 10)
	if len(all) != 3 {
		t.Fatalf("expected 3 persisted entries after restart, got %d: %+v", len(all), all)
	}
	// Visited page comes first.
	if !all[0].Visited || all[0].URL != "https://example.com/jobs" || all[0].Title != "Open Roles — Example Corp" {
		t.Fatalf("expected visited page first, got %+v", all[0])
	}

	// Read-first contract: after entering the origin, persisted observed URL is
	// permitted while an unobserved fabricated deep link is still refused.
	if !b2.nav.allowNavigate("https://example.com/") {
		t.Fatal("first entry to origin must be allowed")
	}
	if !b2.nav.allowNavigate("https://example.com/jobs/42") {
		t.Fatal("persisted observed URL must remain navigable")
	}
	if b2.nav.allowNavigate("https://example.com/jobs/999-fabricated") {
		t.Fatal("fabricated unobserved URL must be refused")
	}
}

func TestNavLinkGraph_PrunesExpiredEntries(t *testing.T) {
	p := newNavProvenance()
	now := time.Now().UTC()
	p.mu.Lock()
	p.recordObservedEntryLocked("https://example.com/old", "Old", true, now.Add(-linkGraphTTL-time.Hour))
	p.recordObservedEntryLocked("https://example.com/fresh", "Fresh", true, now)
	p.pruneLinkGraphLocked(now)
	p.mu.Unlock()

	got := p.queryLinkGraph("", "", 10)
	if len(got) != 1 || got[0].URL != "https://example.com/fresh" {
		t.Fatalf("expected only fresh entry after pruning, got %+v", got)
	}
}
