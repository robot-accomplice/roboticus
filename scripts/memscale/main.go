// Command memscale grows a COPY of a Roboticus store with synthetic episodic memories, for the scale
// test of the memory search bake-off (docs/decisions/2026-12-09-memory-search.md, criterion
// "Scale path"). It answers one question: at what corpus size does exact vector search (C3, C4)
// get too slow, so that an index or another store (C5, C8, C9, C10) is needed.
//
// WHY synthetic rows look like real ones. Each row is made from two real active episodes:
//   - text: the words of one, with a share of words taken from the other, so FTS posting lists
//     and bm25 statistics grow as real text would;
//   - vector: a weighted sum of the two real vectors plus noise, normalised, so the rows sit near
//     the real data in vector space and compete with the answers (random vectors would not);
//   - created_at: a random time inside the real rows' time span. This is the worst case for
//     recall: freshness cannot separate the answers from the distractors.
//
// No synthetic row may contain an expected answer of any case file: such a row would count as a
// hit. Those strings are removed from the text.
//
// Row i is made from its own seed, so growing a store from 10x to 100x gives the same rows as
// building 100x at once. Run it only on a copy: it writes to the store.
//
//	go run ./scripts/memscale -db ~/.roboticus/eval/scale/state.db -total 31400 -cases '~/.roboticus/eval/recall-cases*.json'
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/vecmath"
)

const (
	synthPrefix   = "synth-"
	donorWeight   = 0.7  // share of the donor episode in the vector
	otherWeight   = 0.3  // share of the second episode in the vector
	noiseWeight   = 0.3  // length of the random unit vector added before normalising
	wordSwapShare = 0.3  // share of donor words replaced by words of the second episode
	previewRunes  = 200  // content_preview length, as the embedder writes it
	batchRows     = 2000 // rows per transaction
)

type source struct {
	id, class, content string
	importance         int
	vec                []float32
	created            time.Time
}

func main() {
	dbPath := flag.String("db", "", "store to grow (a copy, never the live store)")
	total := flag.Int("total", 0, "number of synthetic rows the store must hold after the run")
	casesGlob := flag.String("cases", "", "glob of recall case files; their expected answers are kept out of synthetic text")
	seed := flag.Uint64("seed", 20261209, "random seed")
	flag.Parse()
	if *dbPath == "" || *total <= 0 {
		fail(fmt.Errorf("-db and -total are required"))
	}
	if strings.Contains(*dbPath, string(filepath.Separator)+".roboticus"+string(filepath.Separator)+"state.db") {
		fail(fmt.Errorf("refusing to write to what looks like a live store: %s", *dbPath))
	}
	ctx := context.Background()
	store, err := db.Open(*dbPath)
	if err != nil {
		fail(err)
	}
	defer func() { _ = store.Close() }()

	banned, err := loadExpected(*casesGlob)
	if err != nil {
		fail(err)
	}
	srcs, version, err := loadSources(ctx, store)
	if err != nil {
		fail(err)
	}
	var have int
	if err := store.QueryRowContext(ctx, `SELECT count(*) FROM episodic_memory WHERE id LIKE ?`, synthPrefix+"%").Scan(&have); err != nil {
		fail(err)
	}
	start := time.Now()
	for from := have; from < *total; from += batchRows {
		to := min(from+batchRows, *total)
		if err := insertBatch(ctx, store, srcs, version, banned, *seed, from, to); err != nil {
			fail(err)
		}
	}
	realNN, synthDonor := calibrate(srcs, *seed)
	fmt.Printf(`{"sources":%d,"had":%d,"total":%d,"version":%q,"seconds":%.1f,"real_nn_cosine":%.3f,"synth_donor_cosine":%.3f}`+"\n",
		len(srcs), have, *total, version, time.Since(start).Seconds(), realNN, synthDonor)
}

func loadSources(ctx context.Context, store *db.Store) ([]source, string, error) {
	rows, err := store.QueryContext(ctx, `
		SELECT m.id, m.classification, m.content, m.importance, m.created_at, e.embedding_blob, e.embedding_version
		  FROM episodic_memory m JOIN embeddings e ON e.source_table = 'episodic_memory' AND e.source_id = m.id
		 WHERE m.memory_state IN ('active', 'promoted') AND m.id NOT LIKE ? AND e.embedding_blob IS NOT NULL`, synthPrefix+"%")
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	var out []source
	var version string
	for rows.Next() {
		var s source
		var created string
		var blob []byte
		if err := rows.Scan(&s.id, &s.class, &s.content, &s.importance, &created, &blob, &version); err != nil {
			return nil, "", err
		}
		s.vec = db.BlobToEmbedding(blob)
		if s.created, err = time.Parse(time.DateTime, created); err != nil {
			return nil, "", fmt.Errorf("row %s: %w", s.id, err)
		}
		out = append(out, s)
	}
	if len(out) < 2 {
		return nil, "", fmt.Errorf("the store holds %d embedded episodes; at least 2 are needed", len(out))
	}
	return out, version, rows.Err()
}

func insertBatch(ctx context.Context, store *db.Store, srcs []source, version string, banned *regexp.Regexp, seed uint64, from, to int) error {
	lo, hi := srcs[0].created, srcs[0].created
	for _, s := range srcs {
		if s.created.Before(lo) {
			lo = s.created
		}
		if s.created.After(hi) {
			hi = s.created
		}
	}
	span := hi.Sub(lo)
	return store.InTx(ctx, func(tx *sql.Tx) error { return insertRows(ctx, tx, srcs, version, banned, seed, from, to, lo, span) })
}

func insertRows(ctx context.Context, tx *sql.Tx, srcs []source, version string, banned *regexp.Regexp, seed uint64, from, to int, lo time.Time, span time.Duration) error {
	for i := from; i < to; i++ {
		rng := rand.New(rand.NewPCG(seed, uint64(i)))
		donor, other := srcs[rng.IntN(len(srcs))], srcs[rng.IntN(len(srcs))]
		text := mixText(rng, donor.content, other.content)
		if banned != nil {
			text = banned.ReplaceAllString(text, "x")
		}
		vec := mixVector(rng, donor.vec, other.vec)
		id := fmt.Sprintf("%s%07d", synthPrefix, i)
		created := lo.Add(time.Duration(rng.Int64N(int64(span) + 1))).UTC().Format(time.DateTime)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, created_at) VALUES (?, ?, ?, ?, 'active', ?)`,
			id, donor.class, text, donor.importance, created); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version, created_at)
			 VALUES (?, 'episodic_memory', ?, ?, ?, ?, ?, ?)`,
			"emb-"+id, id, preview(text), db.EmbeddingToBlob(vec), len(vec), version, created); err != nil {
			return err
		}
	}
	return nil
}

// mixText keeps the donor's word order and replaces a share of its words with words of other.
func mixText(rng *rand.Rand, donor, other string) string {
	dw, ow := strings.Fields(donor), strings.Fields(other)
	if len(ow) == 0 {
		return donor
	}
	for i := range dw {
		if rng.Float64() < wordSwapShare {
			dw[i] = ow[rng.IntN(len(ow))]
		}
	}
	return strings.Join(dw, " ")
}

func mixVector(rng *rand.Rand, a, b []float32) []float32 {
	noise := make([]float64, len(a))
	var nn float64
	for i := range noise {
		noise[i] = rng.NormFloat64()
		nn += noise[i] * noise[i]
	}
	nn = math.Sqrt(nn)
	out := make([]float32, len(a))
	var norm float64
	for i := range a {
		v := donorWeight*float64(a[i]) + otherWeight*float64(b[i]) + noiseWeight*noise[i]/nn
		out[i] = float32(v)
		norm += v * v
	}
	norm = math.Sqrt(norm)
	for i := range out {
		out[i] = float32(float64(out[i]) / norm)
	}
	return out
}

func preview(s string) string {
	r := []rune(s)
	if len(r) > previewRunes {
		r = r[:previewRunes]
	}
	return string(r)
}

// loadExpected returns one case-insensitive pattern that matches every expected answer.
func loadExpected(glob string) (*regexp.Regexp, error) {
	if glob == "" {
		return nil, nil
	}
	if strings.HasPrefix(glob, "~/") {
		home, _ := os.UserHomeDir()
		glob = filepath.Join(home, glob[2:])
	}
	files, err := filepath.Glob(glob)
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no case files match %q", glob)
	}
	seen := map[string]bool{}
	var alts []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var cases []struct {
			Expect []string `json:"expect"`
		}
		if err := json.Unmarshal(raw, &cases); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		for _, c := range cases {
			for _, e := range c.Expect {
				k := strings.ToLower(e)
				if k != "" && !seen[k] {
					seen[k] = true
					alts = append(alts, regexp.QuoteMeta(e))
				}
			}
		}
	}
	return regexp.Compile(`(?i)` + strings.Join(alts, "|"))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "memscale:", err)
	os.Exit(1)
}

// calibrationSample is how many synthetic rows calibrate() rebuilds to measure their distance.
const calibrationSample = 1000

// calibrate reports how close the synthetic rows sit to the real ones, so a reader can judge how
// hard the distractors are: the mean cosine of each real episode to its nearest other real
// episode, and the mean cosine of a synthetic row to the real episode it was made from.
func calibrate(srcs []source, seed uint64) (realNN, synthDonor float64) {
	for i, a := range srcs {
		best := -1.0
		for j, b := range srcs {
			if i != j {
				best = max(best, vecmath.CosineSimilarity(a.vec, b.vec))
			}
		}
		realNN += best
	}
	for i := range calibrationSample {
		rng := rand.New(rand.NewPCG(seed, uint64(i)))
		donor, other := srcs[rng.IntN(len(srcs))], srcs[rng.IntN(len(srcs))]
		_ = mixText(rng, donor.content, other.content) // keep the random stream the generator uses
		synthDonor += vecmath.CosineSimilarity(mixVector(rng, donor.vec, other.vec), donor.vec)
	}
	return realNN / float64(len(srcs)), synthDonor / calibrationSample
}
