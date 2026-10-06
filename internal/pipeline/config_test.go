package pipeline

import (
	"reflect"
	"testing"

	"kopos/internal/core"
)

// TestPresetBenchmark_NoDedup pins the fix for the parallel-exercise dedup
// collision: benchmark turns deliberately repeat the same prompt across models,
// iterations, and concurrent lanes — that repetition IS the measurement. In-flight
// dedup (correct for the API preset) would reject concurrent same-prompt turns from
// different models as "duplicate request", so the benchmark preset must disable it.
func TestPresetBenchmark_NoDedup(t *testing.T) {
	if PresetBenchmark().DedupTracking {
		t.Error("benchmark preset must NOT dedup — concurrent same-prompt exercises would collide as duplicates")
	}
}

func TestPresetAPI(t *testing.T) {
	cfg := PresetAPI()
	if !cfg.InjectionDefense {
		t.Error("API preset should have injection defense")
	}
	if !cfg.DedupTracking {
		t.Error("API preset should have dedup tracking")
	}
	if cfg.InferenceMode != InferenceStandard {
		t.Error("API preset should use standard inference")
	}
	if !cfg.NicknameRefinement {
		t.Error("API preset should have nickname refinement")
	}
	if cfg.ChannelLabel != "api" {
		t.Errorf("expected channel label 'api', got %q", cfg.ChannelLabel)
	}
}

func TestPresetBenchmark(t *testing.T) {
	api := PresetAPI()
	bench := PresetBenchmark()
	if bench.ChannelLabel != "benchmark" {
		t.Errorf("expected benchmark channel label, got %q", bench.ChannelLabel)
	}
	if bench.DedupTracking {
		t.Error("benchmark preset must disable dedup (concurrent same-prompt exercises must not collide)")
	}
	// Apart from the two intentional differences (connector label + dedup), the
	// benchmark preset mirrors the API pipeline.
	bench.ChannelLabel = api.ChannelLabel
	bench.DedupTracking = api.DedupTracking
	if !reflect.DeepEqual(bench, api) {
		t.Fatal("benchmark preset should differ from API preset only by connector label and dedup")
	}
}

func TestLocalFirstPartyPresetsOnlyDifferByChannelLabel(t *testing.T) {
	cli := PresetCLI()
	for name, cfg := range map[string]Config{
		"tui":   PresetTUI(),
		"voice": PresetVoice(),
	} {
		if cfg.ChannelLabel != name {
			t.Fatalf("%s preset channel label = %q", name, cfg.ChannelLabel)
		}
		cfg.ChannelLabel = cli.ChannelLabel
		if !reflect.DeepEqual(cfg, cli) {
			t.Fatalf("%s preset should only differ from CLI preset by channel label", name)
		}
	}
}

func TestPresetStreaming(t *testing.T) {
	cfg := PresetStreaming()
	if cfg.InferenceMode != InferenceStreaming {
		t.Error("streaming preset should use streaming inference")
	}
	if cfg.NicknameRefinement {
		t.Error("streaming preset should not have nickname refinement")
	}
	if cfg.GuardSet != GuardSetStream {
		t.Error("streaming preset should use stream guard set")
	}
}

func TestPresetChannel(t *testing.T) {
	cfg := PresetChannel("telegram")
	if !cfg.SpecialistControls {
		t.Error("channel preset should have specialist controls")
	}
	if !cfg.SkillFirstEnabled {
		t.Error("channel preset should have skill-first")
	}
	if cfg.AuthorityMode != AuthorityChannel {
		t.Error("channel preset should use channel authority")
	}
	if cfg.ChannelLabel != "telegram" {
		t.Errorf("expected channel label 'telegram', got %q", cfg.ChannelLabel)
	}
}

func TestPresetCron(t *testing.T) {
	cfg := PresetCron()
	if cfg.DedupTracking {
		t.Error("cron preset should not have dedup tracking")
	}
	if cfg.DelegatedExecution {
		t.Error("cron preset should not have delegated execution")
	}
	if cfg.AuthorityMode != AuthoritySelfGen {
		t.Error("cron preset should use self-generated authority")
	}
}

// An unconfigured API resolves to the shipped Peer default, never to Operator: the HTTP API cannot
// say who is calling.
func TestResolveSecurityClaim_APIKey(t *testing.T) {
	auth := ResolveSecurityClaim(AuthorityAPIKey, nil, core.DefaultClaimSecurityConfig()).Authority
	if auth != core.AuthorityPeer {
		t.Errorf("API key should resolve to Peer, got %v", auth)
	}
}

func TestResolveSecurityClaim_Channel_Allowlisted(t *testing.T) {
	// Allowlisted sender gets Peer (DefaultClaimSecurityConfig.AllowlistAuthority).
	// Rust default: allowlist → Peer, trusted → Operator.
	claim := &ChannelClaimContext{
		SenderID:            "user123",
		SenderInAllowlist:   true,
		AllowlistConfigured: true,
	}
	auth := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig()).Authority
	if auth != core.AuthorityPeer {
		t.Errorf("allowlisted sender should be Peer, got %v", auth)
	}
}

func TestResolveSecurityClaim_Channel_Trusted(t *testing.T) {
	// Trusted sender gets Operator (DefaultClaimSecurityConfig.TrustedAuthority).
	claim := &ChannelClaimContext{
		SenderID:         "user456",
		TrustedSenderIDs: []string{"user456", "user789"},
	}
	auth := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig()).Authority
	if auth != core.AuthorityOperator {
		t.Errorf("trusted sender should be Operator, got %v", auth)
	}
}

func TestResolveSecurityClaim_Channel_Unknown(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "stranger",
	}
	auth := ResolveSecurityClaim(AuthorityChannel, claim, core.DefaultClaimSecurityConfig()).Authority
	if auth != core.AuthorityExternal {
		t.Errorf("unknown sender should be External, got %v", auth)
	}
}

func TestResolveSecurityClaim_SelfGen(t *testing.T) {
	// A scheduled/internal turn authors itself: no sender to authenticate, so it gets its own
	// level rather than inheriting an operator's. Claim is nil because there is no channel.
	auth := ResolveSecurityClaim(AuthoritySelfGen, nil, core.DefaultClaimSecurityConfig()).Authority
	if auth != core.AuthoritySelfGenerated {
		t.Errorf("self-generated turn should be SelfGenerated, got %v", auth)
	}
}

// An exercise started from a control surface (CLI, dashboard control channel) runs as that surface,
// at Operator; nothing else about the benchmark pipeline changes with it.
func TestPresetBenchmarkControlSurface_DiffersOnlyByAuthority(t *testing.T) {
	ctl := PresetBenchmarkControlSurface()
	if ctl.AuthorityMode != AuthorityControlSurface {
		t.Fatalf("authority mode = %v, want AuthorityControlSurface", ctl.AuthorityMode)
	}
	if got := ResolveSecurityClaim(ctl.AuthorityMode, nil, core.DefaultClaimSecurityConfig()).Authority; got != core.AuthorityOperator {
		t.Fatalf("control-surface benchmark resolves to %v, want Operator", got)
	}
	ctl.AuthorityMode = PresetBenchmark().AuthorityMode
	if !reflect.DeepEqual(ctl, PresetBenchmark()) {
		t.Fatal("control-surface benchmark preset must differ from PresetBenchmark only by authority mode")
	}
}
