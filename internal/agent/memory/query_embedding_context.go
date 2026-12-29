package memory

import "context"

// The query vector of one retrieval call travels on the context, like intents (intents_context.go):
// the Retriever is shared across concurrent turns and may hold no per-call state. The vector legs
// of the search candidates read it.

type queryEmbeddingKey struct{}

func withQueryEmbedding(ctx context.Context, vec []float32) context.Context {
	if len(vec) == 0 {
		return ctx
	}
	return context.WithValue(ctx, queryEmbeddingKey{}, vec)
}

func queryEmbeddingFromContext(ctx context.Context) []float32 {
	vec, _ := ctx.Value(queryEmbeddingKey{}).([]float32)
	return vec
}
