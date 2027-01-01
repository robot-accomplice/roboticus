// Command c5 is the prototype of candidate C5 of the memory search bake-off
// (docs/decisions/2026-12-09-memory-search.md): the vector leg in sqlite-vec, through the
// ncruces/go-sqlite3 driver (SQLite compiled to WebAssembly, no cgo). It is its own Go module so
// that its dependencies stay out of the engine's go.mod until C5 wins.
//
// It copies the rows the C3 leg may return (active and promoted episodes, active semantic facts)
// from the store copy named in the baseline into a vec0 table, then answers every baseline query
// vector and compares its top-k with the exact top-k of the C3 leg.
//
//	go run . -baseline ~/.roboticus/eval/searchproto/baseline-100x.json -db ~/.roboticus/eval/searchproto/c5-100x.db
package main

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/asg017/sqlite-vec-go-bindings/ncruces"
	_ "github.com/ncruces/go-sqlite3/driver"
)

const (
	warmups = 2 // untimed searches before the timed one, as a turn finds a warm process
	rounds  = 5 // timed searches per query; the median counts
)

type baseline struct {
	DB      string `json:"db"`
	Version string `json:"version"`
	K       int    `json:"k"`
	Queries []struct {
		Set     string    `json:"set"`
		ID      string    `json:"id"`
		Vec     []float32 `json:"vec"`
		Exact   []string  `json:"exact"`
		ExactUS int64     `json:"exact_us"`
	} `json:"queries"`
}

func main() {
	basePath := flag.String("baseline", "", "baseline JSON from scripts/searchproto/export")
	dbPath := flag.String("db", "", "sqlite-vec database to build (rebuilt when -rebuild)")
	rebuild := flag.Bool("rebuild", false, "drop and rebuild the vec0 table")
	flag.Parse()
	var b baseline
	raw, err := os.ReadFile(expand(*basePath))
	must(err)
	must(json.Unmarshal(raw, &b))

	vdb, err := sql.Open("sqlite3", "file:"+expand(*dbPath))
	must(err)
	vdb.SetMaxOpenConns(1)
	defer func() { _ = vdb.Close() }()

	var vecVersion string
	must(vdb.QueryRow(`SELECT vec_version()`).Scan(&vecVersion))
	var rows int
	buildS := 0.0
	if *rebuild || vdb.QueryRow(`SELECT count(*) FROM v`).Scan(&rows) != nil {
		start := time.Now()
		rows = build(vdb, b)
		buildS = time.Since(start).Seconds()
	}

	var times []float64
	var overlapSum, top1 float64
	exact := make([]float64, 0, len(b.Queries))
	for _, q := range b.Queries {
		blob := floatsToBlob(q.Vec)
		var got []string
		var per []float64
		for r := 0; r < warmups+rounds; r++ {
			start := time.Now()
			got = search(vdb, blob, b.K)
			if r >= warmups {
				per = append(per, float64(time.Since(start).Microseconds())/1000)
			}
		}
		sort.Float64s(per)
		times = append(times, per[len(per)/2])
		exact = append(exact, float64(q.ExactUS)/1000)
		overlapSum += overlap(got, q.Exact)
		if len(got) > 0 && len(q.Exact) > 0 && got[0] == q.Exact[0] {
			top1++
		}
	}
	info, _ := os.Stat(expand(*dbPath))
	n := float64(len(b.Queries))
	fmt.Printf(`{"candidate":"C5 sqlite-vec %s","rows":%d,"build_s":%.1f,"db_mb":%.0f,"p50_ms":%.2f,"p95_ms":%.2f,"exact_p50_ms":%.1f,"exact_p95_ms":%.1f,"overlap_at_k":%.3f,"top1_agree":%.3f,"queries":%d}`+"\n",
		vecVersion, rows, buildS, float64(info.Size())/1048576, pct(times, 50), pct(times, 95), pct(exact, 50), pct(exact, 95), overlapSum/n, top1/n, len(b.Queries))
}

func build(vdb *sql.DB, b baseline) int {
	src, err := sql.Open("sqlite3", "file:"+b.DB+"?mode=ro")
	must(err)
	defer func() { _ = src.Close() }()
	// The same rows db.VectorSearch compares: the C3 leg's eligibility, same embedding version.
	rs, err := src.Query(`
		SELECT e.source_table || '|' || e.source_id, e.embedding_blob
		  FROM embeddings e
		 WHERE e.embedding_version = ? AND e.embedding_blob IS NOT NULL
		   AND ((e.source_table = 'episodic_memory' AND e.source_id IN
		          (SELECT id FROM episodic_memory WHERE memory_state IN ('active', 'promoted')))
		     OR (e.source_table = 'semantic_memory' AND e.source_id IN
		          (SELECT id FROM semantic_memory WHERE memory_state = 'active')))`, b.Version)
	must(err)
	type row struct {
		ref  string
		blob []byte
	}
	var all []row
	for rs.Next() {
		var r row
		must(rs.Scan(&r.ref, &r.blob))
		all = append(all, r)
	}
	must(rs.Err())
	_ = rs.Close()
	dim := len(all[0].blob) / 4

	_, _ = vdb.Exec(`DROP TABLE IF EXISTS v`)
	_, err = vdb.Exec(fmt.Sprintf(`CREATE VIRTUAL TABLE v USING vec0(embedding float[%d] distance_metric=cosine, +ref text)`, dim))
	must(err)
	tx, err := vdb.Begin()
	must(err)
	stmt, err := tx.Prepare(`INSERT INTO v(embedding, ref) VALUES (?, ?)`)
	must(err)
	for _, r := range all {
		_, err := stmt.Exec(r.blob, r.ref)
		must(err)
	}
	must(stmt.Close())
	must(tx.Commit())
	return len(all)
}

func search(vdb *sql.DB, blob []byte, k int) []string {
	rs, err := vdb.Query(`SELECT ref FROM v WHERE embedding MATCH ? AND k = ? ORDER BY distance`, blob, k)
	must(err)
	defer func() { _ = rs.Close() }()
	var out []string
	for rs.Next() {
		var ref string
		must(rs.Scan(&ref))
		out = append(out, ref)
	}
	return out
}

func overlap(got, want []string) float64 {
	if len(want) == 0 {
		return 1
	}
	in := map[string]bool{}
	for _, g := range got {
		in[g] = true
	}
	hit := 0
	for _, w := range want {
		if in[w] {
			hit++
		}
	}
	return float64(hit) / float64(len(want))
}

func floatsToBlob(v []float32) []byte {
	out := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(f))
	}
	return out
}

func pct(v []float64, p int) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[min(len(s)-1, len(s)*p/100)]
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "c5:", err)
		os.Exit(1)
	}
}
