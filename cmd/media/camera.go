package media

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/camera"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

const (
	defaultCameraProofTimeout = 30 * time.Second
	defaultCameraOutputFile   = "roboticus-camera-frame.jpg"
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
		outputPath, _ := cmd.Flags().GetString("out")
		consent, _ := cmd.Flags().GetBool("consent")

		providers := map[string]camera.Provider{}
		if consent {
			provider, err := camera.NewFFmpegAVFoundationProvider(camera.FFmpegAVFoundationConfig{ExecutablePath: ffmpegPath})
			if err != nil {
				return err
			}
			providers[camera.ProviderFFmpegAVF] = provider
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
			fmt.Printf("Frame       %s\n", outputPath)
			fmt.Printf("Provider    %s\n", result.Frame.Provider)
			fmt.Printf("Device      %s\n", result.Frame.DeviceID)
			fmt.Printf("Media       %s\n", result.Frame.ContentType)
			fmt.Printf("Size        %d bytes\n", len(result.Frame.Data))
			if result.Frame.Width > 0 && result.Frame.Height > 0 {
				fmt.Printf("Dimensions  %dx%d\n", result.Frame.Width, result.Frame.Height)
			}
			fmt.Printf("Latency     %s\n", result.Latency.Round(time.Millisecond))
			fmt.Printf("StorageRef  %s\n", result.ContentPart.StorageRef)
		})
		return nil
	},
}

func init() {
	cameraCaptureCmd.Flags().Bool("enable-for-drill", false, "temporarily enable camera for this manual proof command")
	cameraCaptureCmd.Flags().Bool("consent", false, "explicitly grant camera capture consent for this command")
	cameraCaptureCmd.Flags().String("provider", camera.ProviderFFmpegAVF, "camera provider")
	cameraCaptureCmd.Flags().String("device", "", "camera device identifier; for ffmpeg AVFoundation use values like 0:none")
	cameraCaptureCmd.Flags().String("ffmpeg-bin", "", "ffmpeg executable path")
	cameraCaptureCmd.Flags().String("out", defaultCameraOutputFile, "captured frame output path")

	cameraCmd.AddCommand(cameraCaptureCmd)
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
