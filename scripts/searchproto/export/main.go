// Command export writes the baseline for the store prototypes of the memory search bake-off
// (docs/decisions/2026-12-09-memory-search.md, C5 and C10): the query vector of every recall case,
// made by the same embedder and task prefix a turn uses, and the exact top-k of the C3 leg
// (db.VectorSearch) with its time. A prototype answers the same vectors; its top-k overlap with
// the exact top-k is its recall against exact search, and the pipeline above the leg is the same.
//
//	go run ./scripts/searchproto/export -config ~/.roboticus/eval/scale100/roboticus.toml \
//	  -cases '~/.roboticus/eval/recall-cases*.json' -out baseline.json
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	memorycore "roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// topK is the limit the episodic and semantic tiers pass to the search legs.
const topK = 20

type query struct {
	Set     string    `json:"set"`
	ID      string    `json:"id"`
	Query   string    `json:"query"`
	Vec     []float32 `json:"vec"`
	Exact   []string  `json:"exact"`    // source_table|source_id, best first
	ExactUS int64     `json:"exact_us"` // time of db.VectorSearch for this query
}

type baseline struct {
	DB      string  `json:"db"`
	Version string  `json:"version"`
	K       int     `json:"k"`
	Queries []query `json:"queries"`
}

func main() {
	cfgPath := flag.String("config", "", "roboticus.toml of the store copy")
	casesGlob := flag.String("cases", "", "glob of recall case files")
	out := flag.String("out", "", "output JSON file")
	flag.Parse()
	if *cfgPath == "" || *casesGlob == "" || *out == "" {
		fail(fmt.Errorf("-config, -cases and -out are required"))
	}
	ctx := context.Background()
	cfg, err := core.LoadConfigFromFile(expand(*cfgPath))
	if err != nil {
		fail(err)
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		fail(err)
	}
	defer func() { _ = store.Close() }()
	ec, stop, err := daemon.LocalEmbedder(ctx, &cfg)
	if err != nil {
		fail(err)
	}
	defer stop()

	files, _ := filepath.Glob(expand(*casesGlob))
	if len(files) == 0 {
		fail(fmt.Errorf("no case files match %q", *casesGlob))
	}
	b := baseline{DB: cfg.Database.Path, Version: ec.CurrentEmbeddingVersion(), K: topK}
	for _, f := range files {
		cases, err := memorycore.LoadRecallCases(f)
		if err != nil {
			fail(err)
		}
		set := strings.TrimSuffix(filepath.Base(f), ".json")
		for _, c := range cases {
			vec, err := ec.EmbedSingle(ctx, c.Query, llm.TaskSearchQuery)
			if err != nil {
				fail(fmt.Errorf("%s/%s: %w", set, c.ID, err))
			}
			start := time.Now()
			res := db.VectorSearch(ctx, store, vec, b.Version, topK, nil, db.SearchPool{})
			q := query{Set: set, ID: c.ID, Query: c.Query, Vec: vec, ExactUS: time.Since(start).Microseconds()}
			for _, r := range res {
				q.Exact = append(q.Exact, r.SourceTable+"|"+r.SourceID)
			}
			b.Queries = append(b.Queries, q)
		}
	}
	raw, err := json.Marshal(b)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(expand(*out), raw, 0o600); err != nil {
		fail(err)
	}
	fmt.Printf(`{"queries":%d,"version":%q,"out":%q}`+"\n", len(b.Queries), b.Version, *out)
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "export:", err)
	os.Exit(1)
}
