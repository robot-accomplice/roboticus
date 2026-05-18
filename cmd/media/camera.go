package media

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/camera"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mediadevices"
	"roboticus/internal/pipeline"
)

const (
	defaultCameraProofTimeout = 30 * time.Second
	defaultCameraOutputFile   = "roboticus-camera-frame.jpg"
	defaultCameraVisionPrompt = "Describe what is visible in this camera frame. Base the answer only on the image."
)

var cameraCmd = &cobra.Command{
	Use:   "camera",
	Short: "Exercise runtime-owned camera services",
	Long:  "Exercise Roboticus camera capture through the central runtime camera package. These commands do not call the HTTP API or channel connectors.",
}

var cameraCaptureCmd = &cobra.Command{
	Use:   "capture",
	Short: "Capture one consented camera frame through the runtime camera service",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		ccfg := cameraConfigFromCore(cfg)
		enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
		if enableForDrill {
			ccfg.Enabled = true
		}
		providerName, _ := cmd.Flags().GetString("provider")
		deviceID, _ := cmd.Flags().GetString("device")
		ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
		imageSnapPath, _ := cmd.Flags().GetString("imagesnap-bin")
		outputPath, _ := cmd.Flags().GetString("out")
		consent, _ := cmd.Flags().GetBool("consent")

		providers := map[string]camera.Provider{}
		if consent {
			var err error
			providers, err = cameraProvidersForCommand(providerName, ffmpegPath, imageSnapPath)
			if err != nil {
				return err
			}
		}
		svc := camera.NewService(ccfg, providers)
		consentState := llm.ConsentDenied
		if consent {
			consentState = llm.ConsentGranted
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultCameraProofTimeout)
		defer cancel()
		result, err := svc.Capture(ctx, camera.CaptureRequest{
			Provider:    providerName,
			DeviceID:    deviceID,
			RequestedBy: "cli",
			Channel:     "cli",
			Purpose:     "manual release proof",
			Consent:     consentState,
			Retention:   llm.RetentionEphemeral,
		})
		if err != nil {
			return err
		}
		if err := os.WriteFile(outputPath, result.Frame.Data, 0o600); err != nil {
			return fmt.Errorf("write captured frame: %w", err)
		}
		cmdutil.OutputResult(struct {
			Provider  string `json:"provider"`
			Device    string `json:"device"`
			MediaType string `json:"media_type"`
			Width     int    `json:"width,omitempty"`
			Height    int    `json:"height,omitempty"`
			Bytes     int    `json:"bytes"`
			Latency   string `json:"latency"`
			Path      string `json:"path"`
			Storage   string `json:"storage_ref"`
		}{
			Provider:  result.Frame.Provider,
			Device:    result.Frame.DeviceID,
			MediaType: result.Frame.ContentType,
			Width:     result.Frame.Width,
			Height:    result.Frame.Height,
			Bytes:     len(result.Frame.Data),
			Latency:   result.Latency.Round(time.Millisecond).String(),
			Path:      outputPath,
			Storage:   result.ContentPart.StorageRef,
		}, func(any) {
			printMediaField("Frame", outputPath)
			printMediaField("Provider", result.Frame.Provider)
			printMediaField("Device", result.Frame.DeviceID)
			printMediaField("Media", result.Frame.ContentType)
			printMediaField("Size", fmt.Sprintf("%d bytes", len(result.Frame.Data)))
			if result.Frame.Width > 0 && result.Frame.Height > 0 {
				printMediaField("Dimensions", fmt.Sprintf("%dx%d", result.Frame.Width, result.Frame.Height))
			}
			printMediaField("Latency", result.Latency.Round(time.Millisecond).String())
			printMediaField("StorageRef", result.ContentPart.StorageRef)
		})
		return nil
	},
}

var cameraDescribeCmd = &cobra.Command{
	Use:   "describe [prompt]",
	Short: "Capture one frame and route it through the normal vision pipeline",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		prompt := defaultCameraVisionPrompt
		if len(args) == 1 && strings.TrimSpace(args[0]) != "" {
			prompt = strings.TrimSpace(args[0])
		}
		modelOverride, _ := cmd.Flags().GetString("model")
		if strings.TrimSpace(modelOverride) == "" {
			modelOverride = strings.TrimSpace(cfg.Multimodal.VisionModel)
		}
		if modelOverride == "" {
			return fmt.Errorf("vision model is required; pass --model <provider/model> or configure multimodal.vision_model")
		}

		result, outputPath, err := captureFrameForCommand(cmd, cfg)
		if err != nil {
			return err
		}
		if err := os.WriteFile(outputPath, result.Frame.Data, 0o600); err != nil {
			return fmt.Errorf("write captured frame: %w", err)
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

		ctx, cancel := context.WithTimeout(cmd.Context(), 10*defaultCameraProofTimeout)
		defer cancel()
		runtime, err := daemon.NewLocalPipelineRuntime(ctx, &cfg, store)
		if err != nil {
			return err
		}
		defer runtime.Close()

		cameraPart := result.ContentPart
		cameraPart.Data = base64.StdEncoding.EncodeToString(result.Frame.Data)
		cameraPart.MediaType = result.Frame.ContentType
		if err := llm.ValidateContentPart(cameraPart); err != nil {
			return fmt.Errorf("validate camera frame content part: %w", err)
		}
		agentName := cfg.Agent.Name
		if strings.TrimSpace(agentName) == "" {
			agentName = "Roboticus"
		}
		outcome, err := pipeline.RunPipeline(ctx, runtime.Pipeline, pipeline.PresetCLI(), pipeline.Input{
			Content:       prompt,
			ContentParts:  []llm.ContentPart{llm.TextPart(prompt), cameraPart},
			AgentName:     agentName,
			Platform:      "camera",
			SenderID:      "local-cli",
			ChatID:        "local-cli",
			ModelOverride: modelOverride,
			NoCache:       true,
		})
		if err != nil {
			return err
		}

		cmdutil.OutputResult(struct {
			Prompt    string `json:"prompt"`
			Response  string `json:"response"`
			Model     string `json:"model,omitempty"`
			Provider  string `json:"provider"`
			Device    string `json:"device"`
			MediaType string `json:"media_type"`
			Width     int    `json:"width,omitempty"`
			Height    int    `json:"height,omitempty"`
			Bytes     int    `json:"bytes"`
			Latency   string `json:"capture_latency"`
			Path      string `json:"path"`
			Storage   string `json:"storage_ref"`
		}{
			Prompt:    prompt,
			Response:  outcome.Content,
			Model:     outcome.Model,
			Provider:  result.Frame.Provider,
			Device:    result.Frame.DeviceID,
			MediaType: result.Frame.ContentType,
			Width:     result.Frame.Width,
			Height:    result.Frame.Height,
			Bytes:     len(result.Frame.Data),
			Latency:   result.Latency.Round(time.Millisecond).String(),
			Path:      outputPath,
			Storage:   result.ContentPart.StorageRef,
		}, func(any) {
			printMediaField("Frame", outputPath)
			printMediaField("Prompt", prompt)
			printMediaField("Response", outcome.Content)
			printMediaField("Model", outcome.Model)
			printMediaField("Provider", result.Frame.Provider)
			printMediaField("Device", result.Frame.DeviceID)
			printMediaField("Media", result.Frame.ContentType)
			printMediaField("Size", fmt.Sprintf("%d bytes", len(result.Frame.Data)))
			if result.Frame.Width > 0 && result.Frame.Height > 0 {
				printMediaField("Dimensions", fmt.Sprintf("%dx%d", result.Frame.Width, result.Frame.Height))
			}
			printMediaField("Capture", result.Latency.Round(time.Millisecond).String())
			printMediaField("StorageRef", result.ContentPart.StorageRef)
		})
		return nil
	},
}

var cameraDevicesCmd = &cobra.Command{
	Use:   "devices",
	Short: "List cameras and capture sources",
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		providerName, _ := cmd.Flags().GetString("provider")
		ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
		imageSnapPath, _ := cmd.Flags().GetString("imagesnap-bin")
		opts := mediadevices.Options{
			Provider:        providerName,
			FFmpegPath:      ffmpegPath,
			ImageSnapPath:   imageSnapPath,
			PreferredCamera: cfg.Camera.DefaultDeviceID,
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), defaultCameraProofTimeout)
		defer cancel()
		inventory, err := mediadevices.DefaultService(opts).List(ctx, opts)
		if err != nil {
			return err
		}
		inventory.Devices = mediadevices.FilterByKind(inventory.Devices, mediadevices.KindVideoInput, mediadevices.KindScreenInput)
		cmdutil.OutputResult(inventory, func(any) {
			printMediaDevices(inventory.Devices)
		})
		return nil
	},
}

func init() {
	cameraDevicesCmd.Flags().String("provider", camera.ProviderFFmpegAVF, "camera provider")
	cameraDevicesCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	cameraDevicesCmd.Flags().String("imagesnap-bin", "", "imagesnap executable path")

	cameraCaptureCmd.Flags().Bool("enable-for-drill", false, "temporarily enable camera for this manual proof command")
	cameraCaptureCmd.Flags().Bool("consent", false, "explicitly grant camera capture consent for this command")
	cameraCaptureCmd.Flags().String("provider", camera.ProviderFFmpegAVF, "camera provider")
	cameraCaptureCmd.Flags().String("device", "", "camera device identifier; for ffmpeg AVFoundation use values like 0:none, for imagesnap use camera names")
	cameraCaptureCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	cameraCaptureCmd.Flags().String("imagesnap-bin", "", "imagesnap executable path")
	cameraCaptureCmd.Flags().String("out", defaultCameraOutputFile, "captured frame output path")

	cameraDescribeCmd.Flags().Bool("enable-for-drill", false, "temporarily enable camera for this manual proof command")
	cameraDescribeCmd.Flags().Bool("consent", false, "explicitly grant camera capture consent for this command")
	cameraDescribeCmd.Flags().String("provider", camera.ProviderFFmpegAVF, "camera provider")
	cameraDescribeCmd.Flags().String("device", "", "camera device identifier; for ffmpeg AVFoundation use values like 0:none, for imagesnap use camera names")
	cameraDescribeCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	cameraDescribeCmd.Flags().String("imagesnap-bin", "", "imagesnap executable path")
	cameraDescribeCmd.Flags().String("out", defaultCameraOutputFile, "captured frame output path")
	cameraDescribeCmd.Flags().String("model", "", "vision-capable model override")

	cameraCmd.AddCommand(cameraDevicesCmd, cameraCaptureCmd, cameraDescribeCmd)
}

func cameraConfigFromCore(cfg core.Config) camera.Config {
	return camera.Config{
		Enabled:          cfg.Camera.Enabled,
		DefaultProvider:  cfg.Camera.DefaultProvider,
		DefaultDeviceID:  cfg.Camera.DefaultDeviceID,
		RequireConsent:   cfg.Camera.RequireConsent,
		MaxCaptureBytes:  cfg.Camera.MaxCaptureBytes,
		DefaultRetention: cfg.Camera.DefaultRetention,
	}
}

func captureFrameForCommand(cmd *cobra.Command, cfg core.Config) (*camera.CaptureResult, string, error) {
	ccfg := cameraConfigFromCore(cfg)
	enableForDrill, _ := cmd.Flags().GetBool("enable-for-drill")
	if enableForDrill {
		ccfg.Enabled = true
	}
	providerName, _ := cmd.Flags().GetString("provider")
	deviceID, _ := cmd.Flags().GetString("device")
	ffmpegPath, _ := cmd.Flags().GetString("ffmpeg-bin")
	imageSnapPath, _ := cmd.Flags().GetString("imagesnap-bin")
	outputPath, _ := cmd.Flags().GetString("out")
	consent, _ := cmd.Flags().GetBool("consent")

	providers := map[string]camera.Provider{}
	if consent {
		var err error
		providers, err = cameraProvidersForCommand(providerName, ffmpegPath, imageSnapPath)
		if err != nil {
			return nil, "", err
		}
	}
	svc := camera.NewService(ccfg, providers)
	consentState := llm.ConsentDenied
	if consent {
		consentState = llm.ConsentGranted
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), defaultCameraProofTimeout)
	defer cancel()
	result, err := svc.Capture(ctx, camera.CaptureRequest{
		Provider:    providerName,
		DeviceID:    deviceID,
		RequestedBy: "cli",
		Channel:     "cli",
		Purpose:     "manual release proof",
		Consent:     consentState,
		Retention:   llm.RetentionEphemeral,
	})
	if err != nil {
		return nil, "", err
	}
	return result, outputPath, nil
}

func cameraProvidersForCommand(providerName, ffmpegPath, imageSnapPath string) (map[string]camera.Provider, error) {
	providerName = strings.ToLower(strings.TrimSpace(providerName))
	if providerName == "" {
		providerName = camera.ProviderFFmpegAVF
	}
	providers := map[string]camera.Provider{}
	switch providerName {
	case camera.ProviderFFmpegAVF:
		provider, err := camera.NewFFmpegAVFoundationProvider(camera.FFmpegAVFoundationConfig{ExecutablePath: ffmpegPath})
		if err != nil {
			return nil, err
		}
		providers[camera.ProviderFFmpegAVF] = provider
	case camera.ProviderImageSnap:
		provider, err := camera.NewImageSnapProvider(camera.ImageSnapConfig{ExecutablePath: imageSnapPath})
		if err != nil {
			return nil, err
		}
		providers[camera.ProviderImageSnap] = provider
	default:
		return nil, fmt.Errorf("unsupported camera provider %q", providerName)
	}
	return providers, nil
}
