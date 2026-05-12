package memorystate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/db"
)

// ReadWorking returns working memory rows from the configured store projection.
func ReadWorking(ctx context.Context, store *db.Store, sessionID string, limit int) (map[string]any, error) {
	rows, err := db.NewRouteQueries(store).ListWorkingMemory(ctx, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("query working memory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []map[string]any
	for rows.Next() {
		var id, sid, entryType, content, createdAt string
		var importance int
		if err := rows.Scan(&id, &sid, &entryType, &content, &importance, &createdAt); err != nil {
			return nil, fmt.Errorf("read working memory row: %w", err)
		}
		entries = append(entries, map[string]any{
			"id": id, "session_id": sid, "entry_type": entryType,
			"content": content, "importance": importance, "created_at": createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate working memory: %w", err)
	}
	return map[string]any{"entries": nonNil(entries)}, nil
}

// ReadEpisodic returns recent episodic memory rows from the configured store projection.
func ReadEpisodic(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	rows, err := db.NewRouteQueries(store).ListEpisodicMemory(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("query episodic memory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []map[string]any
	for rows.Next() {
		var id, classification, content, createdAt string
		var importance int
		if err := rows.Scan(&id, &classification, &content, &importance, &createdAt); err != nil {
			return nil, fmt.Errorf("read episodic memory row: %w", err)
		}
		entries = append(entries, map[string]any{
			"id": id, "classification": classification,
			"content": content, "importance": importance, "created_at": createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate episodic memory: %w", err)
	}
	return map[string]any{"entries": nonNil(entries)}, nil
}

// ReadSemantic returns semantic memory rows from the configured store projection.
func ReadSemantic(ctx context.Context, store *db.Store, category string, limit int) (map[string]any, error) {
	rows, err := db.NewRouteQueries(store).ListSemanticMemory(ctx, category, limit)
	if err != nil {
		return nil, fmt.Errorf("query semantic memory: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []map[string]any
	for rows.Next() {
		var id, cat, key, value string
		var confidence float64
		var row map[string]any
		if category == "" {
			var createdAt string
			if err := rows.Scan(&id, &cat, &key, &value, &confidence, &createdAt); err != nil {
				return nil, fmt.Errorf("read semantic memory row: %w", err)
			}
			row = map[string]any{
				"id": id, "category": cat, "key": key, "value": value,
				"confidence": confidence, "created_at": createdAt,
			}
		} else if err := rows.Scan(&id, &cat, &key, &value, &confidence); err != nil {
			return nil, fmt.Errorf("read semantic memory row: %w", err)
		} else {
			row = map[string]any{
				"id": id, "category": cat, "key": key, "value": value,
				"confidence": confidence,
			}
		}
		entries = append(entries, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate semantic memory: %w", err)
	}
	return map[string]any{"entries": nonNil(entries)}, nil
}

// Categories returns semantic memory category counts from the configured store projection.
func Categories(ctx context.Context, store *db.Store) (map[string]any, error) {
	rows, err := db.NewRouteQueries(store).SemanticCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("query semantic memory categories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var categories []map[string]any
	for rows.Next() {
		var category string
		var count int64
		if err := rows.Scan(&category, &count); err != nil {
			return nil, fmt.Errorf("read semantic category row: %w", err)
		}
		categories = append(categories, map[string]any{"category": category, "count": count})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate semantic categories: %w", err)
	}
	return map[string]any{"categories": nonNil(categories)}, nil
}

// Search returns LIKE-backed memory search rows across persisted memory tiers.
func Search(ctx context.Context, store *db.Store, query string, limit int) (map[string]any, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	rq := db.NewRouteQueries(store)
	pattern := "%" + query + "%"
	results := make([]map[string]any, 0)

	working, err := rq.SearchWorkingMemory(ctx, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search working memory: %w", err)
	}
	if err := appendMemorySearchRows(working, &results); err != nil {
		return nil, err
	}

	episodic, err := rq.SearchEpisodicMemory(ctx, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search episodic memory: %w", err)
	}
	if err := appendMemorySearchRows(episodic, &results); err != nil {
		return nil, err
	}

	semantic, err := rq.SearchSemanticMemory(ctx, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search semantic memory: %w", err)
	}
	if err := appendMemorySearchRows(semantic, &results); err != nil {
		return nil, err
	}

	return map[string]any{"results": results}, nil
}

// Analytics returns memory-system read metrics from persisted local telemetry.
func Analytics(ctx context.Context, store *db.Store, hours int) (map[string]any, error) {
	rq := db.NewRouteQueries(store)
	offset := strconv.Itoa(-hours)
	totalTurns, turnsWithMemory, err := rq.RetrievalQualityAvg(ctx, offset)
	if err != nil {
		return nil, fmt.Errorf("query memory analytics totals: %w", err)
	}
	hitRate := 0.0
	if totalTurns > 0 {
		hitRate = float64(turnsWithMemory) / float64(totalTurns)
	}
	avgUtilization, err := rq.CachePerformance(ctx, offset)
	if err != nil {
		return nil, fmt.Errorf("query memory utilization: %w", err)
	}
	tierDist, err := complexityDistribution(ctx, rq, offset)
	if err != nil {
		return nil, err
	}
	memoryROI, err := memoryROI(ctx, rq, offset)
	if err != nil {
		return nil, err
	}
	entryCounts, err := memoryEntryCounts(ctx, rq)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"period_hours":           hours,
		"total_turns":            totalTurns,
		"retrieval_hits":         turnsWithMemory,
		"hit_rate":               hitRate,
		"avg_budget_utilization": avgUtilization,
		"memory_roi":             memoryROI,
		"tier_distribution":      tierDist,
		"entry_counts":           entryCounts,
	}, nil
}

func appendMemorySearchRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}, results *[]map[string]any) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, tier, entryType, content, createdAt string
		if err := rows.Scan(&id, &tier, &entryType, &content, &createdAt); err != nil {
			return fmt.Errorf("read memory search row: %w", err)
		}
		*results = append(*results, map[string]any{
			"id": id, "tier": tier, "entry_type": entryType,
			"content": content, "created_at": createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate memory search rows: %w", err)
	}
	return nil
}

func complexityDistribution(ctx context.Context, rq *db.RouteQueries, offset string) (map[string]int64, error) {
	rows, err := rq.ComplexityDistribution(ctx, offset)
	if err != nil {
		return nil, fmt.Errorf("query memory complexity distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()
	tierDist := make(map[string]int64)
	for rows.Next() {
		var level string
		var count int64
		if err := rows.Scan(&level, &count); err != nil {
			return nil, fmt.Errorf("read memory complexity row: %w", err)
		}
		tierDist[level] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate memory complexity rows: %w", err)
	}
	return tierDist, nil
}

func memoryROI(ctx context.Context, rq *db.RouteQueries, offset string) (float64, error) {
	avgGradeWithMem, err := rq.MemoryROIWithMemory(ctx, offset)
	if err != nil {
		return 0, fmt.Errorf("query memory ROI with memory: %w", err)
	}
	avgGradeWithoutMem, err := rq.MemoryROIWithoutMemory(ctx, offset)
	if err != nil {
		return 0, fmt.Errorf("query memory ROI without memory: %w", err)
	}
	if avgGradeWithoutMem == 0 {
		return 0, nil
	}
	return (avgGradeWithMem - avgGradeWithoutMem) / avgGradeWithoutMem, nil
}

func memoryEntryCounts(ctx context.Context, rq *db.RouteQueries) (map[string]int64, error) {
	counts := make(map[string]int64)
	queries := []struct {
		name string
		fn   func(context.Context) (int64, error)
	}{
		{"working", rq.CountWorkingMemory},
		{"episodic", rq.CountEpisodicMemory},
		{"semantic", rq.CountSemanticMemory},
		{"procedural", rq.CountProceduralMemory},
		{"relationship", rq.CountRelationshipMemory},
	}
	for _, query := range queries {
		count, err := query.fn(ctx)
		if err != nil {
			return nil, fmt.Errorf("query %s memory count: %w", query.name, err)
		}
		counts[query.name] = count
	}
	return counts, nil
}

func nonNil(entries []map[string]any) []map[string]any {
	if entries == nil {
		return []map[string]any{}
	}
	return entries
}
