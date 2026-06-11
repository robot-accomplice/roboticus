package voice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	piperBinary               = "piper"
	piperOutputFilename       = "speech.wav"
	piperModelFlag            = "--model"
	piperConfigFlag           = "--config"
	piperOutputFileFlag       = "--output_file"
	piperSpeakerFlag          = "--speaker"
	PiperDefaultModelFilename = "en_US-lessac-low.onnx"
	piperModelExt             = ".onnx"
	piperVoicesDirName        = "piper"
)

type PiperConfig struct {
	ExecutablePath string
	ModelPath      string
	VoiceID        string
	RuntimeDir     string
}

type PiperSynthesizer struct {
	executablePath  string
	modelPath       string
	modelConfigPath string
	voicesDir       string
}

func NewPiperSynthesizer(cfg PiperConfig) (*PiperSynthesizer, error) {
	runtimeDir := piperRuntimeDir(cfg.RuntimeDir)
	exe, err := resolvePiperExecutable(cfg.ExecutablePath, runtimeDir)
	if err != nil {
		return nil, err
	}
	voicesDir := PiperVoicesDir(runtimeDir)
	modelPath, modelConfigPath, err := resolvePiperModel(cfg.ModelPath, runtimeDir, cfg.VoiceID)
	if err != nil {
		return nil, err
	}
	return &PiperSynthesizer{
		executablePath:  exe,
		modelPath:       modelPath,
		modelConfigPath: modelConfigPath,
		voicesDir:       voicesDir,
	}, nil
}

func resolvePiperExecutable(configured, runtimeDir string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", classify(FailureUnavailable, fmt.Errorf("configured piper executable %q unavailable: %w", configured, err))
		}
		return configured, nil
	}
	packaged := filepath.Join(piperRuntimeDir(runtimeDir), "bin", piperExecutableName())
	if _, err := os.Stat(packaged); err == nil {
		return packaged, nil
	}
	path, err := exec.LookPath(piperBinary)
	if err != nil {
		return "", classify(FailureUnavailable, fmt.Errorf("piper executable not found in packaged runtime path %q or on PATH", packaged))
	}
	return path, nil
}

func resolvePiperModel(configured, runtimeDir, voiceID string) (string, string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", "", classify(FailureUnavailable, fmt.Errorf("configured piper model %q unavailable: %w", configured, err))
		}
		return configured, piperModelConfigPath(configured), nil
	}
	packaged := PiperModelPath(runtimeDir)
	if _, err := os.Stat(packaged); err != nil {
		if strings.TrimSpace(voiceID) != "" && !piperSpeakerIDIsValid(strings.TrimSpace(voiceID)) {
			return resolveInstalledPiperVoice(PiperVoicesDir(runtimeDir), voiceID)
		}
		return "", "", classify(FailureUnavailable, fmt.Errorf("piper model path is required; packaged model %q unavailable: %w", packaged, err))
	}
	configPath := piperModelConfigPath(packaged)
	if _, err := os.Stat(configPath); err != nil {
		return "", "", classify(FailureUnavailable, fmt.Errorf("piper model config %q unavailable: %w", configPath, err))
	}
	return packaged, configPath, nil
}

func DefaultPiperModelPath() string {
	return PiperModelPath(core.ConfigDir())
}

func DefaultPiperVoicesDir() string {
	return PiperVoicesDir(core.ConfigDir())
}

func PiperModelPath(runtimeDir string) string {
	return filepath.Join(PiperVoicesDir(piperRuntimeDir(runtimeDir)), PiperDefaultModelFilename)
}

func PiperVoicesDir(runtimeDir string) string {
	return filepath.Join(piperRuntimeDir(runtimeDir), "models", piperVoicesDirName)
}

func piperRuntimeDir(configured string) string {
	if strings.TrimSpace(configured) != "" {
		return configured
	}
	return core.ConfigDir()
}

func piperExecutableName() string {
	if runtime.GOOS == "windows" {
		return piperBinary + ".exe"
	}
	return piperBinary
}

func piperModelConfigPath(modelPath string) string {
	return modelPath + ".json"
}

func (s *PiperSynthesizer) Synthesize(ctx context.Context, req SynthesisRequest) (*SynthesisResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("piper synthesizer is nil"))
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, classify(FailureInvalidAudio, fmt.Errorf("synthesis text is empty"))
	}
	start := time.Now()
	dir, err := os.MkdirTemp("", "roboticus-piper-*")
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("create piper temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()

	outputPath := filepath.Join(dir, piperOutputFilename)
	modelPath, modelConfigPath, err := s.resolveSynthesisModel(req.Voice)
	if err != nil {
		return nil, err
	}
	args := buildPiperSynthesisArgs(modelPath, modelConfigPath, outputPath, req.Voice)
	cmd := exec.CommandContext(ctx, s.executablePath, args...)
	cmd.Env = piperCommandEnv(runtime.GOOS, s.executablePath, os.Environ())
	cmd.Stdin = strings.NewReader(text + "\n")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("piper failed: %w: %s", err, strings.TrimSpace(string(output))))
	}
	audio, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, classify(FailureBackendFailed, fmt.Errorf("read piper output: %w", err))
	}
	if len(audio) == 0 {
		return nil, classify(FailureBackendFailed, fmt.Errorf("piper produced empty audio"))
	}
	return &SynthesisResult{
		Audio:         audio,
		Backend:       BackendPiper,
		Model:         modelPath,
		Voice:         req.Voice,
		Latency:       time.Since(start),
		Format:        AudioWav,
		SourceChannel: req.SourceChannel,
	}, nil
}

func (s *PiperSynthesizer) resolveSynthesisModel(voiceID string) (string, string, error) {
	return resolvePiperSynthesisModel(s.modelPath, s.modelConfigPath, s.voicesDir, voiceID)
}

func resolvePiperSynthesisModel(defaultModelPath, defaultConfigPath, voicesDir, voiceID string) (string, string, error) {
	voiceID = strings.TrimSpace(voiceID)
	if voiceID == "" || piperSpeakerIDIsValid(voiceID) {
		return defaultModelPath, defaultConfigPath, nil
	}
	return resolveInstalledPiperVoice(voicesDir, voiceID)
}

func resolveInstalledPiperVoice(voicesDir, voiceID string) (string, string, error) {
	voiceID = strings.TrimSpace(voiceID)
	if filepath.Base(voiceID) != voiceID {
		return "", "", classify(FailureUnavailable, fmt.Errorf("piper voice %q is not an installed voice id; use --tts-model for explicit paths", voiceID))
	}
	modelName := voiceID
	if !strings.HasSuffix(modelName, piperModelExt) {
		modelName += piperModelExt
	}
	modelPath := filepath.Join(piperRuntimeDir(voicesDir), modelName)
	if _, err := os.Stat(modelPath); err != nil {
		return "", "", classify(FailureUnavailable, fmt.Errorf("piper voice %q is not installed. Install %s and %s under %s, or pass --tts-model with an explicit Piper model path", voiceID, modelName, modelName+".json", piperRuntimeDir(voicesDir)))
	}
	configPath := piperModelConfigPath(modelPath)
	if _, err := os.Stat(configPath); err != nil {
		return "", "", classify(FailureUnavailable, fmt.Errorf("piper voice %q is missing config %s. Install the matching .onnx.json file next to %s", voiceID, filepath.Base(configPath), modelName))
	}
	return modelPath, configPath, nil
}

// piperCommandEnv returns the environment for launching piper. On macOS the
// bundled piper binary links libespeak-ng/libpiper_phonemize/libonnxruntime via
// @rpath but ships no embedded rpath, so the dynamic loader is pointed at the
// executable's own directory where the vendored dylibs live. Other platforms
// ship their shared libraries beside the binary and resolve them normally, so
// the base environment is returned unchanged.
func piperCommandEnv(goos, executablePath string, baseEnv []string) []string {
	if goos != "darwin" {
		return baseEnv
	}
	const key = "DYLD_LIBRARY_PATH"
	libDir := filepath.Dir(executablePath)
	env := make([]string, 0, len(baseEnv)+1)
	for _, kv := range baseEnv {
		if existing, ok := strings.CutPrefix(kv, key+"="); ok {
			if existing != "" {
				libDir += string(os.PathListSeparator) + existing
			}
			continue
		}
		env = append(env, kv)
	}
	env = append(env, key+"="+libDir)
	return env
}

func buildPiperSynthesisArgs(modelPath, modelConfigPath, outputPath, speaker string) []string {
	args := []string{piperModelFlag, modelPath}
	if strings.TrimSpace(modelConfigPath) != "" {
		args = append(args, piperConfigFlag, modelConfigPath)
	}
	args = append(args, piperOutputFileFlag, outputPath)
	if trimmed := strings.TrimSpace(speaker); piperSpeakerIDIsValid(trimmed) {
		args = append(args, piperSpeakerFlag, trimmed)
	}
	return args
}

func piperSpeakerIDIsValid(speaker string) bool {
	if speaker == "" {
		return false
	}
	_, err := strconv.Atoi(speaker)
	return err == nil
}
