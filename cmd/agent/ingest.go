package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/internal/db"
)

var ingestCmd = &cobra.Command{
	Use:   "ingest [path]",
	Short: "Ingest documents into the knowledge system",
	Long:  "Reads markdown and text files from a directory and ingests them into the agent's knowledge graph and memory system.",
	Args:  cobra.ExactArgs(1),
	RunE:  runIngest,
}

func init() {
	ingestCmd.Flags().Bool("recursive", true, "Recursively process subdirectories")
	ingestCmd.Flags().StringSlice("extensions", []string{".md", ".txt", ".text"}, "File extensions to process")
	ingestCmd.Flags().Int("chunk-size", 512, "Maximum chunk size in characters")
	ingestCmd.Flags().Bool("dry-run", false, "Show what would be ingested without writing")
}

func runIngest(cmd *cobra.Command, args []string) error {
	dirPath := args[0]
	recursive, _ := cmd.Flags().GetBool("recursive")
	extensions, _ := cmd.Flags().GetStringSlice("extensions")
	chunkSize, _ := cmd.Flags().GetInt("chunk-size")
	dryRun, _ := cmd.Flags().GetBool("dry-run")

	// Validate path
	info, err := os.Stat(dirPath)
	if err != nil {
		return fmt.Errorf("cannot access %s: %w", dirPath, err)
	}

	var files []string
	extSet := make(map[string]bool)
	for _, ext := range extensions {
		extSet[ext] = true
	}

	if info.IsDir() {
		walkFn := func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && !recursive && path != dirPath {
				return filepath.SkipDir
			}
			ext := strings.ToLower(filepath.Ext(path))
			if extSet[ext] {
				files = append(files, path)
			}
			return nil
		}
		if err := filepath.WalkDir(dirPath, walkFn); err != nil {
			return fmt.Errorf("walking directory: %w", err)
		}
	} else {
		files = []string{dirPath}
	}

	if len(files) == 0 {
		fmt.Println("No matching files found.")
		return nil
	}

	printAgentField("Files", fmt.Sprintf("%d", len(files)))

	// Open (creating if absent) the database for persistence (unless dry-run).
	var store *db.Store
	if !dryRun {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		var closeStore func()
		store, closeStore, err = cmdutil.OpenRuntimeStore(&cfg)
		if err != nil {
			return err
		}
		defer closeStore()
	}

	totalChunks := 0
	var dryRunRows [][]string
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: skipping %s: %v\n", file, err)
			continue
		}

		content := string(data)
		chunks := chunkText(content, chunkSize)
		totalChunks += len(chunks)

		if dryRun {
			dryRunRows = append(dryRunRows, []string{file, fmt.Sprintf("%d", len(chunks)), fmt.Sprintf("%d", len(data))})
			continue
		}

		// Derive category from file path relative to ingest root.
		relPath, _ := filepath.Rel(dirPath, file)
		if relPath == "" {
			relPath = filepath.Base(file)
		}
		category := "ingested:" + strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))

		for i, chunk := range chunks {
			chunkKey := fmt.Sprintf("%s#chunk%d", relPath, i)
			id := db.NewID()
			_, err := store.ExecContext(cmd.Context(),
				`INSERT OR REPLACE INTO semantic_memory (id, category, key, value, confidence)
				 VALUES (?, ?, ?, ?, 0.7)`,
				id, category, chunkKey, chunk,
			)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to store chunk %s: %v\n", chunkKey, err)
			}
		}

		printAgentField("Ingested", fmt.Sprintf("%s (%d chunks)", file, len(chunks)))
	}

	if dryRun {
		if len(dryRunRows) > 0 {
			cmdutil.OutputTable([]string{"File", "Chunks", "Bytes"}, dryRunRows)
		}
		printAgentField("Total Chunks", fmt.Sprintf("%d", totalChunks))
	} else {
		printAgentField("Semantic Memory", fmt.Sprintf("%d chunks from %d files", totalChunks, len(files)))
	}

	return nil
}

// chunkText splits text into chunks of approximately maxChars characters,
// breaking at paragraph boundaries when possible.
func chunkText(text string, maxChars int) []string {
	if len(text) <= maxChars {
		return []string{text}
	}

	var chunks []string
	paragraphs := strings.Split(text, "\n\n")
	current := ""

	for _, para := range paragraphs {
		if len(current)+len(para)+2 > maxChars && current != "" {
			chunks = append(chunks, strings.TrimSpace(current))
			current = ""
		}
		if current != "" {
			current += "\n\n"
		}
		current += para
	}
	if strings.TrimSpace(current) != "" {
		chunks = append(chunks, strings.TrimSpace(current))
	}

	return chunks
}
