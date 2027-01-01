package memory

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// The episodic rerank blends cosine similarity between the query vector and each candidate's
// stored vector. A stored vector from another embedding model lives in another vector space, so
// its similarity to the query is meaningless: a 768-dim nomic vector against a 128-dim n-gram
// query scores 0, and two models with equal dimensions score noise. KOP-417 recorded exactly
// that: bench queries embedded on the n-gram floor ranked against a nomic corpus. The rerank must
// load only vectors written under the query's embedding_version.
func TestLoadStoredEmbeddings_OnlyQueryEmbeddingVersion(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()
	queryVersion := ec.CurrentEmbeddingVersion()
	const otherModelVersion = "nomic-embed-text|search_prefix|ollama-0.5"

	vec, err := ec.EmbedSingle(ctx, "deploy the app", llm.TaskSearchDocument)
	if err != nil {
		t.Fatal(err)
	}
	sameModel, otherModel := db.NewID(), db.NewID()
	for id, version := range map[string]string{sameModel: queryVersion, otherModel: otherModelVersion} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
			 VALUES (?, 'episodic_memory', ?, 'deploy the app', ?, ?, ?)`,
			db.NewID(), id, db.EmbeddingToBlob(vec), len(vec), version); err != nil {
			t.Fatal(err)
		}
	}

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	got := retriever.loadStoredEmbeddings(ctx, "episodic_memory", queryVersion, []string{sameModel, otherModel})

	if _, ok := got[sameModel]; !ok {
		t.Error("vector written under the query's embedding_version was not loaded")
	}
	if _, ok := got[otherModel]; ok {
		t.Errorf("vector written under %q was loaded for a %q query; it must never rank against it", otherModelVersion, queryVersion)
	}
}

type recordingObserver struct {
	events []struct {
		eventType string
		status    string
		details   map[string]any
	}
}

func (r *recordingObserver) RecordEvent(eventType, status, _, _ string, details map[string]any) string {
	r.events = append(r.events, struct {
		eventType string
		status    string
		details   map[string]any
	}{eventType: eventType, status: status, details: details})
	return ""
}

func (r *recordingObserver) RecordTimedEvent(string, string, string, string, time.Time, string, map[string]any) string {
	return ""
}
func (r *recordingObserver) SetSummaryField(string, any)         {}
func (r *recordingObserver) IncrementSummaryCounter(string, int) {}

// TestLoadStoredEmbeddings_RecordsDiagnosticWhenVersionFilterDropsAll verifies KOP-463:
// when candidates exist but none match the requested embedding_version, a warn diagnostic
// event records the candidate count, requested version, and source table.
func TestLoadStoredEmbeddings_RecordsDiagnosticWhenVersionFilterDropsAll(t *testing.T) {
	store := testutil.TempStore(t)
	ec := ngramEmbedClient()
	queryVersion := ec.CurrentEmbeddingVersion()
	const staleVersion = "old-embed-model|v1"

	vec, err := ec.EmbedSingle(context.Background(), "release checklist", llm.TaskSearchDocument)
	if err != nil {
		t.Fatal(err)
	}
	staleID := db.NewID()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
		 VALUES (?, 'episodic_memory', ?, 'release checklist', ?, ?, ?)`,
		db.NewID(), staleID, db.EmbeddingToBlob(vec), len(vec), staleVersion); err != nil {
		t.Fatal(err)
	}

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)

	got := retriever.loadStoredEmbeddings(ctx, "episodic_memory", queryVersion, []string{staleID})
	if len(got) != 0 {
		t.Fatalf("expected 0 matched vectors, got %d", len(got))
	}
	if len(obs.events) != 1 {
		t.Fatalf("expected 1 diagnostic event, got %d", len(obs.events))
	}
	ev := obs.events[0]
	if ev.eventType != "memory_embedding_version_filter_empty" || ev.status != "warn" {
		t.Errorf("unexpected event: %+v", ev)
	}
	if ev.details["candidate_count"] != 1 || ev.details["embedding_version"] != queryVersion || ev.details["source_table"] != "episodic_memory" {
		t.Errorf("unexpected details: %+v", ev.details)
	}
}
