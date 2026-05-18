package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/video"
)

const (
	defaultVideoProofTimeout = 5 * time.Minute
	defaultVideoOutputDir    = "roboticus-video-frames"
	defaultVideoPrompt       = "Describe what is visible in this video. Base the answer only on the extracted frames."
)

var videoCmd = &cobra.Command{
	Use:   "video",
	Short: "Exercise runtime-owned video understanding services",
	Long:  "Exercise Roboticus video understanding through runtime-owned frame extraction and the central multimodal pipeline. These commands do not call the HTTP API or channel connectors.",
}

var videoDescribeCmd = &cobra.Command{
	Use:   "describe <video-file> [prompt]",
	Short: "Extract representative frames and route them through the normal vision pipeline",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		prompt := defaultVideoPrompt
		if len(args) == 2 && strings.TrimSpace(args[1]) != "" {
			prompt = strings.TrimSpace(args[1])
		}
		modelOverride, _ := cmd.Flags().GetString("model")
		if strings.TrimSpace(modelOverride) == "" {
			modelOverride = strings.TrimSpace(cfg.Multimodal.VisionModel)
		}
		if modelOverride == "" {
			return fmt.Errorf("vision model is required; pass --model <provider/model> or configure multimodal.vision_model")
		}

		enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
		frameLimit, _ := cmd.Flags().GetInt("frames")
		ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
		outDir, _ := cmd.Flags().GetString("out-dir")
		vcfg := videoConfigFromCore(cfg, frameLimit, ffmpegPath)
		if enableForDrill {
			vcfg.Enabled = true
		}
		svc := video.NewService(vcfg, nil)
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultVideoProofTimeout)
		defer cancel()
		result, err := svc.Extract(ctx, video.DescribeInput{
			VideoPath: args[0],
			Source:    llm.SourceVideo,
			Retention: llm.RetentionEphemeral,
		})
		if err != nil {
			return err
		}
		framePaths, err := writeVideoFrames(outDir, result.Frames)
		if err != nil {
			return err
		}

		if cfg.Database.Path != ":memory:" {
			if err := cmdutil.EnsureParentDir(cfg.Database.Path); err != nil {
				return fmt.Errorf("prepare runtime database path: %w", err)
			}
		}
		store, err := db.Open(cfg.Database.Path)
		if err != nil {
			return fmt.Errorf("open runtime database: %w", err)
		}
		defer func() { _ = store.Close() }()

		runtime, err := daemon.NewLocalPipelineRuntime(ctx, &cfg, store)
		if err != nil {
			return err
		}
		defer runtime.Close()

		parts := make([]llm.ContentPart, 0, len(result.Parts)+1)
		parts = append(parts, llm.TextPart(prompt))
		parts = append(parts, result.Parts...)
		agentName := cfg.Agent.Name
		if strings.TrimSpace(agentName) == "" {
			agentName = "Roboticus"
		}
		outcome, err := pipeline.RunPipeline(ctx, runtime.Pipeline, pipeline.PresetCLI(), pipeline.Input{
			Content:       prompt,
			ContentParts:  parts,
			AgentName:     agentName,
			Platform:      "video",
			SenderID:      "local-cli",
			ChatID:        "local-cli",
			ModelOverride: modelOverride,
			NoCache:       true,
		})
		if err != nil {
			return err
		}

		cmdutil.OutputResult(struct {
			Prompt     string   `json:"prompt"`
			Response   string   `json:"response"`
			Model      string   `json:"model,omitempty"`
			Video      string   `json:"video"`
			Frames     []string `json:"frames"`
			FrameCount int      `json:"frame_count"`
			Latency    string   `json:"extraction_latency"`
		}{
			Prompt:     prompt,
			Response:   outcome.Content,
			Model:      outcome.Model,
			Video:      result.VideoPath,
			Frames:     framePaths,
			FrameCount: len(result.Frames),
			Latency:    result.Latency.Round(time.Millisecond).String(),
		}, func(any) {
			printMediaField("Video", result.VideoPath)
			printMediaField("Frames", fmt.Sprintf("%d", len(result.Frames)))
			for _, path := range framePaths {
				printMediaField("Frame", path)
			}
			printMediaField("Prompt", prompt)
			printMediaField("Response", outcome.Content)
			printMediaField("Model", outcome.Model)
			printMediaField("Extract", result.Latency.Round(time.Millisecond).String())
		})
		return nil
	},
}

func init() {
	videoDescribeCmd.Flags().Bool("enable-for-drill", false, "temporarily enable video understanding for this manual proof command")
	videoDescribeCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	videoDescribeCmd.Flags().Int("frames", video.DefaultMaxFrames, "maximum representative frames to extract")
	videoDescribeCmd.Flags().String("out-dir", defaultVideoOutputDir, "directory for extracted frame evidence")
	videoDescribeCmd.Flags().String("model", "", "vision-capable model override")
	videoCmd.AddCommand(videoDescribeCmd)
}

func videoConfigFromCore(cfg core.Config, frameLimit int, ffmpegPath string) video.Config {
	return video.Config{
		Enabled:           cfg.Multimodal.VisionEnabled,
		MaxVideoSizeBytes: cfg.Multimodal.MaxVideoSizeBytes,
		MaxFrames:         frameLimit,
		FFmpegPath:        ffmpegPath,
	}
}

func writeVideoFrames(outDir string, frames []video.Frame) ([]string, error) {
	if strings.TrimSpace(outDir) == "" {
		outDir = defaultVideoOutputDir
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, fmt.Errorf("prepare frame output directory: %w", err)
	}
	paths := make([]string, 0, len(frames))
	for _, frame := range frames {
		name := fmt.Sprintf("frame-%03d.jpg", frame.Index)
		path := filepath.Join(outDir, name)
		if err := os.WriteFile(path, frame.Data, 0o600); err != nil {
			return nil, fmt.Errorf("write extracted frame: %w", err)
		}
		paths = append(paths, path)
	}
	return paths, nil
}
