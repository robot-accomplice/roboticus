// Command c10 is the prototype of candidate C10 of the memory search bake-off
// (docs/decisions/2026-12-09-memory-search.md): the vector leg in DuckDB, embedded in the
// process through the duckdb-go driver (cgo, prebuilt library). It is its own Go module so that
// its dependencies stay out of the engine's go.mod until C10 wins.
//
// It copies the rows the C3 leg may return from the store copy named in the baseline into a
// DuckDB table, then answers every baseline query vector two ways and compares each top-k with
// the exact top-k of the C3 leg:
//
//   - exact: array_cosine_distance over every row (DuckDB's vectorised scan);
//
//   - hnsw:  the same query served by an HNSW index of the vss extension (approximate).
//
//     go run . -baseline ~/.roboticus/eval/searchproto/baseline-100x.json -db ~/.roboticus/eval/searchproto/c10-100x.duckdb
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

	_ "github.com/duckdb/duckdb-go/v2"
	_ "modernc.org/sqlite"
)

const (
	warmups = 2 // untimed searches before the timed ones, as a turn finds a warm process
	rounds  = 5 // timed searches per query; the median counts
)

// hnswEfSearch are the HNSW search breadths measured (64 is the vss default).
var hnswEfSearch = []int{64, 256, 1024, 4096}

const ()

type baseline struct {
	DB      string `json:"db"`
	Version string `json:"version"`
	K       int    `json:"k"`
	Queries []struct {
		Vec     []float32 `json:"vec"`
		Exact   []string  `json:"exact"`
		ExactUS int64     `json:"exact_us"`
	} `json:"queries"`
}

func main() {
	basePath := flag.String("baseline", "", "baseline JSON from scripts/searchproto/export")
	dbPath := flag.String("db", "", "DuckDB file to build")
	flag.Parse()
	var b baseline
	raw, err := os.ReadFile(expand(*basePath))
	must(err)
	must(json.Unmarshal(raw, &b))
	_ = os.Remove(expand(*dbPath))
	_ = os.Remove(expand(*dbPath) + ".wal")

	ddb, err := sql.Open("duckdb", expand(*dbPath))
	must(err)
	ddb.SetMaxOpenConns(1)
	defer func() { _ = ddb.Close() }()
	var version string
	must(ddb.QueryRow(`SELECT version()`).Scan(&version))

	start := time.Now()
	rows, dim := build(ddb, b)
	buildS := time.Since(start).Seconds()
	query := fmt.Sprintf(`SELECT ref FROM mem ORDER BY array_cosine_distance(embedding, ?::FLOAT[%d]) LIMIT %d`, dim, b.K)
	report(ddb, b, query, fmt.Sprintf("C10 DuckDB %s exact", version), rows, buildS, *dbPath)

	start = time.Now()
	for _, s := range []string{
		`INSTALL vss`, `LOAD vss`,
		`SET hnsw_enable_experimental_persistence = true`,
		`CREATE INDEX mem_hnsw ON mem USING HNSW (embedding) WITH (metric = 'cosine')`,
	} {
		_, err := ddb.Exec(s)
		must(err)
	}
	indexS := time.Since(start).Seconds()
	// ef_search is how many candidates the HNSW search keeps; more costs time and buys recall.
	for _, ef := range hnswEfSearch {
		_, err := ddb.Exec(fmt.Sprintf(`SET hnsw_ef_search = %d`, ef))
		must(err)
		report(ddb, b, query, fmt.Sprintf("C10 DuckDB %s hnsw ef_search=%d", version, ef), rows, indexS, *dbPath)
	}

	// Prove the HNSW run used the index: the plan must name it.
	var plan string
	r, err := ddb.Query(`EXPLAIN `+query, b.Queries[0].Vec)
	must(err)
	for r.Next() {
		var k, v string
		_ = r.Scan(&k, &v)
		plan += v
	}
	_ = r.Close()
	fmt.Printf(`{"hnsw_in_plan":%t}`+"\n", strings.Contains(strings.ToUpper(plan), "HNSW"))
}

func report(ddb *sql.DB, b baseline, query, name string, rows int, buildS float64, dbPath string) {
	var times, exact []float64
	var overlapSum, top1 float64
	for _, q := range b.Queries {
		vec := q.Vec
		var got, per = []string(nil), []float64(nil)
		for r := 0; r < warmups+rounds; r++ {
			start := time.Now()
			got = search(ddb, query, vec)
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
	info, _ := os.Stat(expand(dbPath))
	size := 0.0
	if info != nil {
		size = float64(info.Size()) / 1048576
	}
	n := float64(len(b.Queries))
	fmt.Printf(`{"candidate":%q,"rows":%d,"build_s":%.1f,"db_mb":%.0f,"p50_ms":%.2f,"p95_ms":%.2f,"exact_p50_ms":%.1f,"exact_p95_ms":%.1f,"overlap_at_k":%.3f,"top1_agree":%.3f,"queries":%d}`+"\n",
		name, rows, buildS, size, pct(times, 50), pct(times, 95), pct(exact, 50), pct(exact, 95), overlapSum/n, top1/n, len(b.Queries))
}

func build(ddb *sql.DB, b baseline) (int, int) {
	src, err := sql.Open("sqlite", "file:"+b.DB+"?mode=ro")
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
	defer func() { _ = rs.Close() }()
	dim, n := 0, 0
	tx, err := ddb.Begin()
	must(err)
	for rs.Next() {
		var ref string
		var blob []byte
		must(rs.Scan(&ref, &blob))
		if dim == 0 {
			dim = len(blob) / 4
			_, err := tx.Exec(fmt.Sprintf(`CREATE TABLE mem (ref VARCHAR, embedding FLOAT[%d])`, dim))
			must(err)
		}
		_, err := tx.Exec(fmt.Sprintf(`INSERT INTO mem VALUES (?, ?::FLOAT[%d])`, dim), ref, blobToFloats(blob))
		must(err)
		n++
	}
	must(rs.Err())
	must(tx.Commit())
	_, err = ddb.Exec(`CHECKPOINT`)
	must(err)
	return n, dim
}

func search(ddb *sql.DB, query string, vec []float32) []string {
	rs, err := ddb.Query(query, vec)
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

func blobToFloats(b []byte) []float32 {
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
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
		fmt.Fprintln(os.Stderr, "c10:", err)
		os.Exit(1)
	}
}
