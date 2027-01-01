package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	memorycore "roboticus/internal/agent/memory"
	"roboticus/internal/memorystate"

	"github.com/spf13/cobra"
)

var memoryCmd = &cobra.Command{
	Use:   "memory",
	Short: "Query and manage memory tiers",
}

var memoryWorkingCmd = &cobra.Command{
	Use:   "working",
	Short: "List working memory entries",
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, _ := cmd.Flags().GetString("session")
		data, err := readLocalWorkingMemory(commandContext(cmd), sessionID, 100)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memoryEpisodicCmd = &cobra.Command{
	Use:   "episodic",
	Short: "List episodic memory entries",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalEpisodicMemory(commandContext(cmd), 100)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memorySemanticCmd = &cobra.Command{
	Use:   "semantic",
	Short: "List semantic memory entries",
	RunE: func(cmd *cobra.Command, args []string) error {
		category, _ := cmd.Flags().GetString("category")
		limit := 200
		if category != "" {
			limit = 100
		}
		data, err := readLocalSemanticMemory(commandContext(cmd), category, limit)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memorySearchCmd = &cobra.Command{
	Use:   "search [query]",
	Short: "Search across all memory tiers",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalMemorySearch(commandContext(cmd), args[0], 20)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memoryStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show memory tier statistics and health",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalMemoryStats(commandContext(cmd), 24)
		if err != nil {
			return err
		}

		// Entry counts by tier.
		if counts := memoryCountMap(data["entry_counts"]); counts != nil {
			rows := make([][]string, 0, 5)
			for _, tier := range []string{"working", "episodic", "semantic", "procedural", "relationship"} {
				count := counts[tier]
				rows = append(rows, []string{tier, fmt.Sprint(count)})
			}
			cmdutil.OutputTable([]string{"Tier", "Entries"}, rows)
		}

		fmt.Println()

		// Retrieval stats.
		if hits := int64Value(data["retrieval_hits"]); hits > 0 {
			printAgentField("Retrieval hits", fmt.Sprint(hits))
		}
		if rate, ok := float64Value(data["hit_rate"]); ok {
			printAgentField("Hit rate", fmt.Sprintf("%.1f%%", rate*100))
		}
		if roi, ok := float64Value(data["memory_roi"]); ok {
			printAgentField("Memory ROI", fmt.Sprintf("%.2f", roi))
		}
		if util, ok := float64Value(data["avg_budget_utilization"]); ok {
			printAgentField("Budget utilization", fmt.Sprintf("%.1f%%", util*100))
		}
		if turns := int64Value(data["total_turns"]); turns > 0 {
			printAgentField("Total turns", fmt.Sprint(turns))
		}

		return nil
	},
}

var memoryConsolidateCmd = &cobra.Command{
	Use:   "consolidate",
	Short: "Run memory curation (index hygiene, consolidation, governance)",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := runLocalMemoryConsolidation(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memoryReindexCmd = &cobra.Command{
	Use:   "reindex",
	Short: "Rebuild memory search index",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := runLocalMemoryReindex(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var memoryClusterCmd = &cobra.Command{
	Use:   "cluster",
	Short: "Group memories into knowledge-graph clusters by embedding similarity",
	Long: "Runs a threshold-incremental clustering pass over all embedded memories, grouping\n" +
		"topically-related ones and persisting the clusters (with keyword labels). Rebuildable:\n" +
		"a run replaces the prior grouping. Feeds cluster-aware recall, consolidation, and the\n" +
		"dashboard cluster view.",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := runLocalMemoryCluster(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func runLocalMemoryCluster(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	n, err := memorycore.ClusterMemories(ctx, store, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"clusters": n}, nil
}

var memoryVaultCmd = &cobra.Command{
	Use:   "vault",
	Short: "Rebuild the agent-owned knowledge-graph Obsidian vault (markdown + wikilinks)",
	Long: "Project the knowledge_facts graph into an AGENT-OWNED Obsidian-style markdown vault\n" +
		"under the agent workspace (<workspace>/knowledge-graph): one note per entity, YAML\n" +
		"frontmatter, and relations as [[wikilinks]]. Rebuildable projection: knowledge_facts\n" +
		"stay authoritative; a run rewrites the vault wholesale.",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := runLocalMemoryVault(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func runLocalMemoryVault(ctx context.Context) (map[string]any, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, err
	}
	workspace := strings.TrimSpace(cfg.Agent.Workspace)
	if workspace == "" {
		return nil, fmt.Errorf("agent.workspace is not configured; the knowledge vault is agent-owned and needs a workspace")
	}
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	facts, err := memorycore.LoadGraphFacts(ctx, store, 0)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(workspace, "knowledge-graph")
	n, err := memorycore.WriteKnowledgeVault(root, facts)
	if err != nil {
		return nil, err
	}
	return map[string]any{"entities": n, "vault": root}, nil
}

var memoryAssociateCmd = &cobra.Command{
	Use:   "associate <entity> [entity...]",
	Short: "HippoRAG-style associative retrieval over the knowledge graph (Personalized PageRank)",
	Long: "Return the entities most ASSOCIATED with the seed entities via multi-hop paths in\n" +
		"the knowledge_facts graph, spreading activation (Personalized PageRank), not just\n" +
		"directly-connected neighbors. A v1.4.0 HippoRAG investigation prototype.",
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := runLocalMemoryAssociate(commandContext(cmd), args)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func runLocalMemoryAssociate(ctx context.Context, seeds []string) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	g, err := memorycore.LoadKnowledgeGraph(ctx, store)
	if err != nil {
		return nil, err
	}
	ranked := g.PersonalizedPageRank(seeds, 0, 0)
	const limit = 10
	items := make([]map[string]any, 0, limit)
	for i, r := range ranked {
		if i >= limit {
			break
		}
		items = append(items, map[string]any{"entity": r.Name, "score": r.Score})
	}
	return map[string]any{"seeds": seeds, "associations": items}, nil
}

func init() {
	memoryWorkingCmd.Flags().String("session", "", "Filter by session ID")
	memorySemanticCmd.Flags().String("category", "", "Filter by category")

	memoryCmd.AddCommand(memoryWorkingCmd, memoryEpisodicCmd, memorySemanticCmd,
		memorySearchCmd, memoryStatsCmd, memoryConsolidateCmd, memoryReindexCmd, memoryClusterCmd, memoryVaultCmd, memoryAssociateCmd)
}

func readLocalWorkingMemory(ctx context.Context, sessionID string, limit int) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return memorystate.ReadWorking(ctx, store, sessionID, limit)
}

func readLocalEpisodicMemory(ctx context.Context, limit int) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return memorystate.ReadEpisodic(ctx, store, limit)
}

func readLocalSemanticMemory(ctx context.Context, category string, limit int) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return memorystate.ReadSemantic(ctx, store, category, limit)
}

func readLocalMemorySearch(ctx context.Context, query string, limit int) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return memorystate.Search(ctx, store, query, limit)
}

func readLocalMemoryStats(ctx context.Context, hours int) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return memorystate.Analytics(ctx, store, hours)
}

func runLocalMemoryConsolidation(ctx context.Context) (map[string]any, error) {
	store, cfg, closeStore, err := cmdutil.OpenStoreWithConfig()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	pipe := memorycore.NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Retention = &cfg.Memory.Retention
	report := pipe.Run(ctx, store)
	return map[string]any{
		"source":              "local_memory_curation",
		"indexed":             report.Indexed,
		"embeddings_backfill": report.EmbeddingsBackfill,
		"deduped":             report.Deduped,
		"promoted":            report.Promoted,
		"distilled":           report.Distilled,
		"superseded":          report.Superseded,
		"confidence_decayed":  report.ConfidenceDecayed,
		"importance_decayed":  report.ImportanceDecayed,
		"pruned":              report.Pruned,
		"orphaned":            report.Orphaned,
		"tier_synced":         report.TierSynced,
		"skills_conf_synced":  report.SkillsConfSynced,
		"phases":              report.Phases,
	}, nil
}

func runLocalMemoryReindex(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	report, err := memorycore.ReindexMemorySearchIndex(ctx, store)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"source":         "local_memory_reindex",
		"cleared":        report.Cleared,
		"indexed":        report.Indexed,
		"skipped_reason": report.SkippedReason,
	}, nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd == nil || cmd.Context() == nil {
		return context.Background()
	}
	return cmd.Context()
}

func int64Value(value any) int64 {
	switch v := value.(type) {
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	default:
		return 0
	}
}

func memoryCountMap(value any) map[string]int64 {
	switch counts := value.(type) {
	case map[string]int64:
		return counts
	case map[string]any:
		out := make(map[string]int64, len(counts))
		for key, value := range counts {
			out[key] = int64Value(value)
		}
		return out
	default:
		return nil
	}
}

func float64Value(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	default:
		return 0, false
	}
}
