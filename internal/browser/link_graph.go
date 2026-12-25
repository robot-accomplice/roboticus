package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Persisted browser link graph constants (KOP-161). Central named constants
// bound disk size and age so the graph behaves as externalized working memory
// rather than an unbounded history log.
const (
	linkGraphFilename     = "nav-link-graph.json"
	linkGraphTTL          = 24 * time.Hour
	linkGraphMaxPerOrigin = 200
	linkGraphMaxTotal     = 2000
	linkGraphDefaultLimit = 20
	linkGraphMaxLimit     = 50
)

// LinkGraphEntry is one URL observed by a real browser_read_page result.
// Only framework-observed reads write entries; agent tools can only query them.
type LinkGraphEntry struct {
	URL        string    `json:"url"`
	Title      string    `json:"title,omitempty"`
	Origin     string    `json:"origin"`
	Visited    bool      `json:"visited,omitempty"`
	ObservedAt time.Time `json:"observed_at"`
}

type persistedLinkGraph struct {
	Version int              `json:"version"`
	Entries []LinkGraphEntry `json:"entries"`
}

// QueryLinkGraph searches the browser's observed link graph without fetching
// any page (read-only, KOP-161). Results are ordered newest-first.
func (b *Browser) QueryLinkGraph(origin, query string, limit int) []LinkGraphEntry {
	if b == nil || b.nav == nil {
		return nil
	}
	return b.nav.queryLinkGraph(origin, query, limit)
}

// attachLinkGraphPath binds a framework-owned persistence file (inside the
// browser profile directory, outside the agent workspace sandbox) and loads
// non-expired observed entries from disk.
func (p *navProvenance) attachLinkGraphPath(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.persistPath = path
	p.loadLinkGraphLocked(time.Now().UTC())
}

func (p *navProvenance) loadLinkGraphLocked(now time.Time) {
	if p.persistPath == "" {
		return
	}
	raw, err := os.ReadFile(p.persistPath)
	if err != nil {
		return
	}
	var disk persistedLinkGraph
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	cutoff := now.Add(-linkGraphTTL)
	if p.entries == nil {
		p.entries = map[string]LinkGraphEntry{}
	}
	for _, e := range disk.Entries {
		n := NormalizeURL(e.URL)
		origin := originOf(n)
		if n == "" || origin == "" {
			continue
		}
		if !e.ObservedAt.IsZero() && e.ObservedAt.Before(cutoff) {
			continue
		}
		e.URL = n
		e.Origin = origin
		p.entries[n] = e
		p.observed[n] = struct{}{}
	}
}

func (p *navProvenance) recordObservedEntryLocked(rawURL, title string, visited bool, now time.Time) {
	n := NormalizeURL(rawURL)
	origin := originOf(n)
	if n == "" || origin == "" {
		return
	}
	if p.entries == nil {
		p.entries = map[string]LinkGraphEntry{}
	}
	title = strings.TrimSpace(title)
	existing, exists := p.entries[n]
	if exists {
		// A direct page visit's document.title takes precedence over a link
		// anchor's label; anchor labels only fill an empty title.
		switch {
		case visited && title != "":
			existing.Title = title
		case existing.Title == "" && title != "":
			existing.Title = title
		}
		existing.Visited = existing.Visited || visited
		existing.ObservedAt = now
		p.entries[n] = existing
	} else {
		p.entries[n] = LinkGraphEntry{
			URL:        n,
			Title:      title,
			Origin:     origin,
			Visited:    visited,
			ObservedAt: now,
		}
	}
	p.observed[n] = struct{}{}
}

func (p *navProvenance) pruneLinkGraphLocked(now time.Time) {
	if len(p.entries) == 0 {
		return
	}
	cutoff := now.Add(-linkGraphTTL)
	byOrigin := map[string][]LinkGraphEntry{}
	for k, e := range p.entries {
		if !e.ObservedAt.IsZero() && e.ObservedAt.Before(cutoff) {
			delete(p.entries, k)
			continue
		}
		byOrigin[e.Origin] = append(byOrigin[e.Origin], e)
	}
	for _, list := range byOrigin {
		if len(list) <= linkGraphMaxPerOrigin {
			continue
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].ObservedAt.After(list[j].ObservedAt)
		})
		for _, drop := range list[linkGraphMaxPerOrigin:] {
			delete(p.entries, drop.URL)
		}
	}
	if len(p.entries) > linkGraphMaxTotal {
		all := make([]LinkGraphEntry, 0, len(p.entries))
		for _, e := range p.entries {
			all = append(all, e)
		}
		sort.Slice(all, func(i, j int) bool {
			return all[i].ObservedAt.After(all[j].ObservedAt)
		})
		for _, drop := range all[linkGraphMaxTotal:] {
			delete(p.entries, drop.URL)
		}
	}
}

func (p *navProvenance) saveLinkGraphLocked(now time.Time) {
	if p.persistPath == "" {
		return
	}
	p.pruneLinkGraphLocked(now)
	entries := make([]LinkGraphEntry, 0, len(p.entries))
	for _, e := range p.entries {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].ObservedAt.Equal(entries[j].ObservedAt) {
			return entries[i].ObservedAt.After(entries[j].ObservedAt)
		}
		return entries[i].URL < entries[j].URL
	})
	payload, err := json.Marshal(persistedLinkGraph{
		Version: 1,
		Entries: entries,
	})
	if err != nil {
		return
	}
	dir := filepath.Dir(p.persistPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := p.persistPath + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p.persistPath)
}

func (p *navProvenance) queryLinkGraph(originFilter, query string, limit int) []LinkGraphEntry {
	if limit <= 0 {
		limit = linkGraphDefaultLimit
	}
	if limit > linkGraphMaxLimit {
		limit = linkGraphMaxLimit
	}
	originNeedle := strings.ToLower(strings.TrimSpace(originFilter))
	queryNeedle := strings.ToLower(strings.TrimSpace(query))
	cutoff := time.Now().UTC().Add(-linkGraphTTL)

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.entries) == 0 {
		return nil
	}
	out := make([]LinkGraphEntry, 0, min(limit, len(p.entries)))
	for _, e := range p.entries {
		if !e.ObservedAt.IsZero() && e.ObservedAt.Before(cutoff) {
			continue
		}
		if originNeedle != "" && !strings.Contains(strings.ToLower(e.Origin), originNeedle) {
			continue
		}
		if queryNeedle != "" {
			if !strings.Contains(strings.ToLower(e.URL), queryNeedle) &&
				!strings.Contains(strings.ToLower(e.Title), queryNeedle) {
				continue
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Visited != out[j].Visited {
			return out[i].Visited
		}
		if !out[i].ObservedAt.Equal(out[j].ObservedAt) {
			return out[i].ObservedAt.After(out[j].ObservedAt)
		}
		return out[i].URL < out[j].URL
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
