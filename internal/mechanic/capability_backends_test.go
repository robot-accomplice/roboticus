package mechanic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/mailruntime"
	"roboticus/internal/voice"
)

// A configured local speech backend that is not installed, and a mailbox whose credential is not
// in the keystore, both fail today only at the moment of use: the operator speaks and nothing
// transcribes, or a send fails after the message is composed. Both are provable without touching
// the network, which is what makes them this domain's business.

func voiceCfg(t *testing.T, stt, tts, whisperPath, modelPath string) *core.Config {
	t.Helper()
	// The keystore holds an OpenAI key, so a cloud role used as filler here is ready. The keyless
	// case has its own test.
	t.Cleanup(llm.WithKeyResolver(func(name string) string {
		if name == "openai_api_key" {
			return "test-key"
		}
		return ""
	}))
	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.STTBackend = stt
	cfg.Voice.TTSBackend = tts
	cfg.Voice.WhisperPath = whisperPath
	cfg.Voice.WhisperModelPath = modelPath
	return &cfg
}

// WHY: a cloud backend's reachability is a NETWORK question. Standard 3 says a check that cannot
// see its evidence declines rather than guesses, so an unreachable OpenAI must never be reported
// from local state — and SpeechBackendsChecked must say 0 so "nothing found" is not read as
// "everything is fine".
func TestCheckLocalSpeechBackends_DeclinesToJudgeACloudBackend(t *testing.T) {
	cfg := voiceCfg(t, "openai", "openai", "", "")
	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("a cloud backend is not judgeable from local state; got %+v", report.Proposed)
	}
	if analysis.SpeechBackendsChecked != 0 {
		t.Errorf("SpeechBackendsChecked = %d, want 0 so the report says 'never looked', not 'looked and fine'",
			analysis.SpeechBackendsChecked)
	}
}

// WHY: this is the finding. whisper.cpp configured with a path that does not exist is a capability
// the operator believes they have.
func TestCheckLocalSpeechBackends_ReportsAMissingExecutableAndModel(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "not-installed", "whisper-cli")
	cfg := voiceCfg(t, "whisper.cpp", "openai", absent, "")
	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)

	if len(report.Proposed) != 2 {
		t.Fatalf("want a finding for the missing executable AND the unset model, got %d: %+v",
			len(report.Proposed), report.Proposed)
	}
	joined := report.Proposed[0].Summary + report.Proposed[1].Summary
	if !strings.Contains(joined, "whisper.cpp") {
		t.Errorf("a finding must name the backend; got %q", joined)
	}
	remediation := report.Proposed[0].Remediation + report.Proposed[1].Remediation
	for _, key := range []string{"voice.whisper_path", "voice.whisper_model_path"} {
		if !strings.Contains(remediation, key) {
			t.Errorf("remediation must name the config key %q that fixes it; got %q", key, remediation)
		}
	}
	if analysis.SpeechBackendsChecked != 1 {
		t.Errorf("SpeechBackendsChecked = %d, want 1 (STT is local, TTS is cloud)", analysis.SpeechBackendsChecked)
	}
}

// WHY: with the bundled whisper sidecar on, the mechanic used to report an affirmative green on a
// box that cannot transcribe at all. The exec-per-call problems were suppressed (correctly - that
// binary is off the path) but nothing took their place, and stt_backend was read verbatim so a box
// with `stt_backend = "openai"` plus the sidecar on also reported "no local backends to check"
// while every transcript was in fact being produced locally. Both halves are asserted here: the
// sidecar's own missing artifacts ARE a finding, and it counts as the local STT backend it is.
func TestCheckLocalSpeechBackends_ReportsAnEnabledSidecarThatCannotRun(t *testing.T) {
	cfg := voiceCfg(t, "openai", "openai", "", "")
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db") // an instance dir with no whisper artifacts
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "b1c4a2e5"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"

	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)

	if len(report.Proposed) == 0 {
		t.Fatal("the sidecar is enabled and neither whisper-server nor its model is installed, yet the mechanic reports the box healthy")
	}
	joined := ""
	for _, p := range report.Proposed {
		joined += p.Summary
	}
	if !strings.Contains(joined, voice.BackendBundledWhisper) {
		t.Errorf("a finding must name the whisper sidecar backend; got %q", joined)
	}
	if analysis.SpeechBackendsChecked != 1 {
		t.Errorf("SpeechBackendsChecked = %d, want 1: the sidecar owns speech-to-text whatever stt_backend says", analysis.SpeechBackendsChecked)
	}
}

// WHY: file presence is not service health. Both sidecar artifacts can be on disk while the daemon
// is not running, or while something else holds the transcriber-facing port, or while the daemon
// still serves an artifact the operator has since re-pinned - and the transcriber refuses in every
// one of those cases. A mechanic that reports the box healthy from `os.Stat` alone is the
// status-says-one-thing-endpoint-serves-another defect this project has already shipped once. The
// finding must also SAY that nothing falls back, because an unusable sidecar means no local
// speech-to-text at all rather than a quiet switch to another engine.
func TestCheckLocalSpeechBackends_ReportsASidecarEndpointServingTheWrongArtifact(t *testing.T) {
	instanceDir := t.TempDir()
	cfg := sidecarCfg(t, instanceDir)
	writeSidecarArtifact(t, llm.WhisperSidecarBinaryPath(instanceDir))
	writeSidecarArtifact(t, llm.WhisperSidecarModelPath(instanceDir, cfg.Voice.WhisperSidecarFile))

	// Attests a real artifact, but not the pinned one: a daemon serving a stale model file.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":          "ok",
			"model":           cfg.Voice.WhisperSidecarModelName,
			"artifact_sha256": "00112233445566778899aabbccddeeff",
		})
	}))
	defer server.Close()
	t.Setenv(llm.EnvWhisperSidecarPort, listenPort(t, server.URL))

	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)

	if len(report.Proposed) == 0 {
		t.Fatal("both artifacts are on disk but the endpoint serves a different model file, yet the mechanic reports the box able to transcribe")
	}
	joined := ""
	for _, p := range report.Proposed {
		joined += p.Summary + " " + p.Remediation
	}
	if !strings.Contains(joined, voice.BackendBundledWhisper) {
		t.Errorf("the finding must name the whisper sidecar backend; got %q", joined)
	}
	if !strings.Contains(joined, voice.WhisperSidecarNoFallbackNote) {
		t.Errorf("the finding must state that nothing falls back to another speech-to-text backend; got %q", joined)
	}
	if analysis.SpeechBackendsChecked != 1 {
		t.Errorf("SpeechBackendsChecked = %d, want 1: the sidecar owns speech-to-text whatever stt_backend says", analysis.SpeechBackendsChecked)
	}
}

// WHY: the counterweight. Without it the check above passes on a change that reports the sidecar
// broken unconditionally, which would flag every working box as broken.
func TestCheckLocalSpeechBackends_AServingSidecarIsNotAFinding(t *testing.T) {
	instanceDir := t.TempDir()
	cfg := sidecarCfg(t, instanceDir)
	writeSidecarArtifact(t, llm.WhisperSidecarBinaryPath(instanceDir))
	writeSidecarArtifact(t, llm.WhisperSidecarModelPath(instanceDir, cfg.Voice.WhisperSidecarFile))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":          "ok",
			"model":           cfg.Voice.WhisperSidecarModelName,
			"artifact_sha256": cfg.Voice.WhisperSidecarSHA256,
		})
	}))
	defer server.Close()
	t.Setenv(llm.EnvWhisperSidecarPort, listenPort(t, server.URL))

	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)
	if len(report.Proposed) != 0 {
		t.Fatalf("a provisioned sidecar serving the pinned artifact must produce no finding; got %+v", report.Proposed)
	}
}

// sidecarCfg is voice with the bundled whisper sidecar enabled and fully pinned, provisioning into
// instanceDir (core.InstanceDir derives that from the database path, as the daemon does).
func sidecarCfg(t *testing.T, instanceDir string) *core.Config {
	t.Helper()
	cfg := voiceCfg(t, "openai", "openai", "", "")
	cfg.Database.Path = filepath.Join(instanceDir, "state.db")
	cfg.Voice.WhisperSidecarEnable = true
	cfg.Voice.WhisperSidecarRepo = "ggerganov/whisper.cpp"
	cfg.Voice.WhisperSidecarRevision = "0123456789abcdef0123456789abcdef01234567"
	cfg.Voice.WhisperSidecarFile = "ggml-base.en.bin"
	cfg.Voice.WhisperSidecarSHA256 = "b1c4a2e5"
	cfg.Voice.WhisperSidecarModelName = "whisper-base.en"
	return cfg
}

// listenPort is the port a test server bound, so ROBOTICUS_WHISPER_SIDECAR_PORT can point the
// runtime's own base-URL helper at it. The override exists for exactly this reason (a co-located
// daemon must not collide with production), so the test drives the real resolution path.
func listenPort(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return u.Port()
}

// writeSidecarArtifact creates an empty file (and its parents) so a presence check finds it.
func writeSidecarArtifact(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// WHY THE VERDICT IS DELEGATED. This check first re-implemented the lookup and searched PATH for
// `whisper-cli` only, while the runtime's ResolveWhisperCPPExecutable also accepts `whisper` — a
// box with a working install would have been reported broken. The verdict must come from the same
// resolver the runtime starts with, so the two can never disagree.
func TestCheckLocalSpeechBackends_AgreesWithTheRuntimeResolver(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "whisper-cli")
	model := filepath.Join(dir, "ggml-base.bin")
	for _, f := range []string{exe, model} {
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	cfg := voiceCfg(t, "whisper.cpp", "openai", exe, model)

	// The resolver is the authority: if it can start, the domain must report nothing.
	if _, err := voice.ResolveWhisperCPPExecutable(exe); err != nil {
		t.Fatalf("fixture is not resolvable, the test would prove nothing: %v", err)
	}
	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)
	if len(report.Proposed) != 0 {
		t.Fatalf("a backend the runtime CAN start must produce no finding; got %+v", report.Proposed)
	}
}

func mailCfg(t *testing.T, oauth bool) *core.Config {
	t.Helper()
	cfg := core.DefaultConfig()
	cfg.Channels.Email = &core.EmailConfig{Enabled: true}
	cfg.Channels.Email.UseOAuth2 = oauth
	return &cfg
}

// WHY: an email channel with no credential REGISTERS and looks active in the boot report. The
// failure lands at send time, on a message the agent already composed.
func TestCheckMailCredentials_ReportsAMailboxThatCannotAuthenticate(t *testing.T) {
	d := capabilityDomain{cfg: mailCfg(t, false), keystore: &fakeSecrets{unlocked: true, values: map[string]string{}}}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMailCredentials(&report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one finding for the missing mailbox password, got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, mailruntime.SecretEmailPassword) {
		t.Errorf("the finding must name the keystore entry to set; got %q", report.Proposed[0].Summary)
	}
	if analysis.MailboxesChecked != 1 {
		t.Errorf("MailboxesChecked = %d, want 1", analysis.MailboxesChecked)
	}
}

// WHY: an OAuth2 mailbox authenticates with a TOKEN, not a password. Reporting the password
// missing on an OAuth mailbox would send the operator to set a secret the runtime never reads.
func TestCheckMailCredentials_ChecksTheCredentialTheMailboxActuallyUses(t *testing.T) {
	ks := &fakeSecrets{unlocked: true, values: map[string]string{mailruntime.SecretEmailPassword: "irrelevant"}}
	d := capabilityDomain{cfg: mailCfg(t, true), keystore: ks}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkMailCredentials(&report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("an OAuth2 mailbox with no token cannot authenticate, whatever password is stored; got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, mailruntime.SecretEmailOAuth2Token) {
		t.Errorf("the finding must name the OAuth2 token, not the password; got %q", report.Proposed[0].Summary)
	}
}

// WHY (standard 3): a LOCKED keystore means the check cannot see its evidence. Reporting every
// mailbox as broken would be a guess, and MailboxesChecked staying 0 is how the report says so.
func TestCheckMailCredentials_DeclinesWhenTheKeystoreIsLocked(t *testing.T) {
	for name, ks := range map[string]CapabilitySecrets{
		"locked":  &fakeSecrets{unlocked: false, values: map[string]string{}},
		"absent":  nil,
		"present": &fakeSecrets{unlocked: true, values: map[string]string{mailruntime.SecretEmailPassword: "s3cret"}},
	} {
		d := capabilityDomain{cfg: mailCfg(t, false), keystore: ks}
		var report DomainReport
		var analysis CapabilityAnalysis
		d.checkMailCredentials(&report, &analysis)
		if len(report.Proposed) != 0 {
			t.Errorf("%s keystore: expected no finding, got %+v", name, report.Proposed)
		}
		if name != "present" && analysis.MailboxesChecked != 0 {
			t.Errorf("%s keystore: MailboxesChecked = %d, want 0 — the check declined rather than passed",
				name, analysis.MailboxesChecked)
		}
	}
}

// WHY: a live instance failed every voice note with HTTP 401 because no OpenAI key was in the
// keystore, and the mechanic said nothing. Reachability stays a network question, but whether the
// key is present is local state, so a keyless cloud backend is a finding.
func TestCheckLocalSpeechBackends_ReportsACloudBackendWithNoKey(t *testing.T) {
	cfg := voiceCfg(t, "openai", "piper", "", "")
	t.Cleanup(llm.WithKeyResolver(func(string) string { return "" }))
	d := capabilityDomain{cfg: cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkLocalSpeechBackends(context.Background(), &report, &analysis)

	var keyless int
	for _, a := range report.Proposed {
		if strings.Contains(a.Summary, "cannot authenticate") && strings.Contains(a.Summary, "speech-to-text") {
			keyless++
		}
	}
	if keyless != 1 {
		t.Fatalf("want one finding for the keyless speech-to-text backend, got %+v", report.Proposed)
	}
}
