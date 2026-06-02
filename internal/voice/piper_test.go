package voice

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeBackend_PiperAliases(t *testing.T) {
	for _, raw := range []string{BackendPiper, BackendAliasPiperTTS} {
		if got := NormalizeBackend(raw); got != BackendPiper {
			t.Fatalf("NormalizeBackend(%q) = %q, want %q", raw, got, BackendPiper)
		}
	}
}

func TestPiperCommandEnv_DarwinPointsLoaderAtBundledDylibs(t *testing.T) {
	exe := filepath.Join("/opt", "roboticus", "voice", "piper", "bin", "piper")
	wantLib := "DYLD_LIBRARY_PATH=" + filepath.Dir(exe)

	// The bundled macOS piper binary links its runtime dylibs via @rpath but
	// ships no embedded rpath, so the loader must be pointed at the executable's
	// own directory where the vendored dylibs live, or it aborts at launch.
	got := piperCommandEnv("darwin", exe, []string{"PATH=/usr/bin"})
	if !envContains(got, wantLib) {
		t.Fatalf("darwin env = %v, want it to contain %q", got, wantLib)
	}

	// Linux/Windows upstream bundles ship their shared libraries beside the
	// binary and resolve them normally, so DYLD must not be injected there.
	gotLinux := piperCommandEnv("linux", exe, []string{"PATH=/usr/bin"})
	for _, kv := range gotLinux {
		if strings.HasPrefix(kv, "DYLD_LIBRARY_PATH=") {
			t.Fatalf("linux env must not set DYLD_LIBRARY_PATH, got %v", gotLinux)
		}
	}
}

func TestPiperCommandEnv_DarwinMergesExistingLibraryPath(t *testing.T) {
	exe := filepath.Join("/opt", "roboticus", "voice", "piper", "bin", "piper")
	got := piperCommandEnv("darwin", exe, []string{"DYLD_LIBRARY_PATH=/custom/lib"})
	want := "DYLD_LIBRARY_PATH=" + filepath.Dir(exe) + string(os.PathListSeparator) + "/custom/lib"
	count := 0
	for _, kv := range got {
		if strings.HasPrefix(kv, "DYLD_LIBRARY_PATH=") {
			count++
			if kv != want {
				t.Fatalf("merged DYLD entry = %q, want %q", kv, want)
			}
		}
	}
	if count != 1 {
		t.Fatalf("want exactly one DYLD_LIBRARY_PATH entry, got %d in %v", count, got)
	}
}

func envContains(env []string, want string) bool {
	for _, kv := range env {
		if kv == want {
			return true
		}
	}
	return false
}

func TestPiperSynthesizerRequiresModelPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_, err := NewPiperSynthesizer(PiperConfig{ExecutablePath: testExecutablePath(t)})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want %s", err, FailureUnavailable)
	}
}

func TestPiperSynthesizerDiscoversPackagedExecutableAndModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	binDir := filepath.Join(home, ".roboticus", "bin")
	modelDir := filepath.Join(home, ".roboticus", "models", "piper")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(binDir, piperExecutableName())
	if err := os.WriteFile(exe, []byte("fake piper"), 0o700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(modelDir, PiperDefaultModelFilename)
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	modelConfig := piperModelConfigPath(model)
	if err := os.WriteFile(modelConfig, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	synth, err := NewPiperSynthesizer(PiperConfig{})
	if err != nil {
		t.Fatalf("NewPiperSynthesizer: %v", err)
	}
	if synth.executablePath != exe {
		t.Fatalf("executable = %q, want %q", synth.executablePath, exe)
	}
	if synth.modelPath != model {
		t.Fatalf("model = %q, want %q", synth.modelPath, model)
	}
	if synth.modelConfigPath != modelConfig {
		t.Fatalf("modelConfig = %q, want %q", synth.modelConfigPath, modelConfig)
	}
}

func TestDefaultConfig_PiperTreatsCloudDefaultsAsUnset(t *testing.T) {
	cfg := DefaultConfig(Config{
		TTSBackend: BackendPiper,
		TTSModel:   DefaultTTSModel,
		TTSVoice:   DefaultTTSVoice,
	})
	if cfg.TTSModel != "" {
		t.Fatalf("TTSModel = %q, want empty packaged-model discovery", cfg.TTSModel)
	}
	if cfg.TTSVoice != "" {
		t.Fatalf("TTSVoice = %q, want empty packaged-voice discovery", cfg.TTSVoice)
	}
}

func TestBuildPiperSynthesisArgsIncludesModelOutputAndSpeaker(t *testing.T) {
	args := buildPiperSynthesisArgs("/models/en.onnx", "/models/en.onnx.json", "/tmp/out.wav", "2")
	want := []string{"--model", "/models/en.onnx", "--config", "/models/en.onnx.json", "--output_file", "/tmp/out.wav", "--speaker", "2"}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q; args=%#v", i, args[i], want[i], args)
		}
	}
}

func TestBuildPiperSynthesisArgsIgnoresEmptyDefaultVoice(t *testing.T) {
	args := buildPiperSynthesisArgs("/models/en.onnx", "", "/tmp/out.wav", "")
	want := []string{"--model", "/models/en.onnx", "--output_file", "/tmp/out.wav"}
	if len(args) != len(want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q; args=%#v", i, args[i], want[i], args)
		}
	}
}

func TestResolvePiperSynthesisModelUsesInstalledVoiceID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	modelDir := filepath.Join(home, ".roboticus", "models", "piper")
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	voiceID := "en_US-ryan-medium"
	model := filepath.Join(modelDir, voiceID+".onnx")
	config := model + ".json"
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	gotModel, gotConfig, err := resolvePiperSynthesisModel("/default.onnx", "/default.onnx.json", modelDir, voiceID)
	if err != nil {
		t.Fatalf("resolvePiperSynthesisModel: %v", err)
	}
	if gotModel != model || gotConfig != config {
		t.Fatalf("model/config = %q/%q, want %q/%q", gotModel, gotConfig, model, config)
	}
}

func TestResolvePiperSynthesisModelRejectsUnknownVoiceID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_, _, err := resolvePiperSynthesisModel("/default.onnx", "/default.onnx.json", DefaultPiperVoicesDir(), "warm-voice")
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want %s", err, FailureUnavailable)
	}
	if !strings.Contains(err.Error(), `piper voice "warm-voice" is not installed`) {
		t.Fatalf("error = %q, want installed voice guidance", err.Error())
	}
}

func TestResolvePiperSynthesisModelRejectsVoicePath(t *testing.T) {
	_, _, err := resolvePiperSynthesisModel("/default.onnx", "/default.onnx.json", DefaultPiperVoicesDir(), "/tmp/voice.onnx")
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want %s", err, FailureUnavailable)
	}
	if !strings.Contains(err.Error(), "not an installed voice id") {
		t.Fatalf("error = %q, want installed voice id guidance", err.Error())
	}
}

func TestBuildPiperSynthesisArgsDoesNotTreatVoiceIDAsSpeaker(t *testing.T) {
	args := buildPiperSynthesisArgs("/models/en.onnx", "/models/en.onnx.json", "/tmp/out.wav", "en_US-ryan-medium")
	for _, arg := range args {
		if arg == "--speaker" {
			t.Fatalf("args = %#v, installed voice IDs must not be passed as Piper speaker indexes", args)
		}
	}
}

func TestNewPiperSynthesizerUsesConfiguredRuntimeDirForPackagedVoice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	runtimeDir := t.TempDir()
	modelDir := filepath.Join(runtimeDir, "models", "piper")
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(modelDir, PiperDefaultModelFilename)
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	synth, err := NewPiperSynthesizer(PiperConfig{
		ExecutablePath: testExecutablePath(t),
		RuntimeDir:     runtimeDir,
	})
	if err != nil {
		t.Fatalf("NewPiperSynthesizer: %v", err)
	}
	if synth.modelPath != model {
		t.Fatalf("model = %q, want %q", synth.modelPath, model)
	}
}

func TestNewPiperSynthesizerUsesConfiguredInstalledVoiceWhenPackagedDefaultMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	runtimeDir := t.TempDir()
	modelDir := filepath.Join(runtimeDir, "models", "piper")
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	voiceID := "en_US-norman-medium"
	model := filepath.Join(modelDir, voiceID+".onnx")
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	synth, err := NewPiperSynthesizer(PiperConfig{
		ExecutablePath: testExecutablePath(t),
		RuntimeDir:     runtimeDir,
		VoiceID:        voiceID,
	})
	if err != nil {
		t.Fatalf("NewPiperSynthesizer: %v", err)
	}
	if synth.modelPath != model {
		t.Fatalf("model = %q, want configured installed voice %q", synth.modelPath, model)
	}
	if synth.modelConfigPath != model+".json" {
		t.Fatalf("modelConfig = %q, want %q", synth.modelConfigPath, model+".json")
	}
}

func TestNewPiperSynthesizerUsesConfiguredRuntimeDirForPackagedExecutable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	runtimeDir := t.TempDir()
	binDir := filepath.Join(runtimeDir, "bin")
	modelDir := filepath.Join(runtimeDir, "models", "piper")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(binDir, piperExecutableName())
	if err := os.WriteFile(exe, []byte("fake piper"), 0o700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(modelDir, PiperDefaultModelFilename)
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	synth, err := NewPiperSynthesizer(PiperConfig{
		RuntimeDir: runtimeDir,
	})
	if err != nil {
		t.Fatalf("NewPiperSynthesizer: %v", err)
	}
	if synth.executablePath != exe {
		t.Fatalf("executable = %q, want %q", synth.executablePath, exe)
	}
}
