// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// ratelimit.go
// ---------------------------------------------------------------------------

func TestRateLimiter_AllowsUpToLimit(t *testing.T) {
	rl := NewRateLimiter(3, time.Second)

	for i := 0; i < 3; i++ {
		if !rl.Allow() {
			t.Errorf("request %d should be allowed", i+1)
		}
	}

	if rl.Allow() {
		t.Error("4th request should be denied")
	}
}

func TestRateLimiter_WindowExpiry(t *testing.T) {
	rl := NewRateLimiter(2, 50*time.Millisecond)

	rl.Allow()
	rl.Allow()

	if rl.Allow() {
		t.Error("should be rate limited")
	}

	time.Sleep(60 * time.Millisecond)

	if !rl.Allow() {
		t.Error("should be allowed after window expires")
	}
}

func TestRateLimiter_SingleRequest(t *testing.T) {
	rl := NewRateLimiter(1, time.Minute)
	if !rl.Allow() {
		t.Error("first request should be allowed")
	}
	if rl.Allow() {
		t.Error("second request should be denied")
	}
}

// ---------------------------------------------------------------------------
// types.go — additional String() coverage for all enum types
// ---------------------------------------------------------------------------

func TestModelTierString(t *testing.T) {
	tests := []struct {
		tier ModelTier
		want string
	}{
		{ModelTierSmall, "small"},
		{ModelTierMedium, "medium"},
		{ModelTierLarge, "large"},
		{ModelTierFrontier, "frontier"},
		{ModelTier(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.tier.String(); got != tt.want {
			t.Errorf("ModelTier(%d).String() = %q, want %q", tt.tier, got, tt.want)
		}
	}
}

func TestAPIFormatString(t *testing.T) {
	tests := []struct {
		f    APIFormat
		want string
	}{
		{APIFormatOpenAI, "openai"},
		{APIFormatAnthropic, "anthropic"},
		{APIFormatOllama, "ollama"},
		{APIFormatGoogle, "google"},
		{APIFormat(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.f.String(); got != tt.want {
			t.Errorf("APIFormat(%d).String() = %q, want %q", tt.f, got, tt.want)
		}
	}
}

func TestDeliveryStatusString(t *testing.T) {
	tests := []struct {
		s    DeliveryStatus
		want string
	}{
		{DeliveryPending, "pending"},
		{DeliveryInFlight, "in_flight"},
		{DeliveryDelivered, "delivered"},
		{DeliveryFailed, "failed"},
		{DeliveryDeadLetter, "dead_letter"},
		{DeliveryStatus(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.s.String(); got != tt.want {
			t.Errorf("DeliveryStatus(%d).String() = %q, want %q", tt.s, got, tt.want)
		}
	}
}

func TestMemoryTierString(t *testing.T) {
	tests := []struct {
		m    MemoryTier
		want string
	}{
		{MemoryTierWorking, "working"},
		{MemoryTierEpisodic, "episodic"},
		{MemoryTierSemantic, "semantic"},
		{MemoryTierProcedural, "procedural"},
		{MemoryTierRelationship, "relationship"},
		{MemoryTier(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.m.String(); got != tt.want {
			t.Errorf("MemoryTier(%d).String() = %q, want %q", tt.m, got, tt.want)
		}
	}
}

func TestSurvivalTierString_Unknown(t *testing.T) {
	if got := SurvivalTier(99).String(); got != "unknown" {
		t.Errorf("unknown SurvivalTier = %q, want unknown", got)
	}
}

func TestAgentStateString_Unknown(t *testing.T) {
	if got := AgentState(99).String(); got != "unknown" {
		t.Errorf("unknown AgentState = %q, want unknown", got)
	}
}

func TestRiskLevelString_Unknown(t *testing.T) {
	if got := RiskLevel(99).String(); got != "unknown" {
		t.Errorf("unknown RiskLevel = %q, want unknown", got)
	}
}

func TestAuthorityLevelString(t *testing.T) {
	tests := []struct {
		a    AuthorityLevel
		want string
	}{
		{AuthorityExternal, "external"},
		{AuthorityPeer, "peer"},
		{AuthoritySelfGenerated, "self_generated"},
		{AuthorityOperator, "operator"},
		{AuthorityLevel(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.a.String(); got != tt.want {
			t.Errorf("AuthorityLevel(%d).String() = %q, want %q", tt.a, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// types.go — ThreatScore boundary values
// ---------------------------------------------------------------------------

func TestThreatScore_AtBoundaries(t *testing.T) {
	// Exactly at clean threshold.
	atClean := ThreatScore(ThreatThresholdClean)
	if atClean.IsClean() {
		t.Error("score at clean threshold should not be clean")
	}
	if !atClean.IsCaution() {
		t.Error("score at clean threshold should be caution")
	}

	// Exactly at caution threshold.
	atCaution := ThreatScore(ThreatThresholdCaution)
	if !atCaution.IsBlocked() {
		t.Error("score at caution threshold should be blocked")
	}
	if atCaution.IsCaution() {
		t.Error("score at caution threshold should not be caution (is blocked)")
	}
}

// ---------------------------------------------------------------------------
// errors.go — additional error coverage
// ---------------------------------------------------------------------------

func TestGobError_AllSentinelErrors(t *testing.T) {
	sentinels := []error{
		ErrConfig, ErrChannel, ErrDatabase, ErrLLM, ErrNetwork,
		ErrPolicy, ErrTool, ErrWallet, ErrInjection, ErrSchedule,
		ErrA2A, ErrIO, ErrSkill, ErrKeystore, ErrInjectionBlocked,
		ErrDuplicate, ErrNotFound, ErrUnauthorized, ErrRateLimited,
		ErrCreditExhausted, ErrGuardExhausted,
	}
	for _, sentinel := range sentinels {
		err := NewError(sentinel, "test")
		if !errors.Is(err, sentinel) {
			t.Errorf("NewError(%v) should match via errors.Is", sentinel)
		}
	}
}

func TestGobError_Is_MismatchCategory(t *testing.T) {
	err := NewError(ErrConfig, "test")
	// Should not match a different category.
	if errors.Is(err, ErrDatabase) {
		t.Error("should not match ErrDatabase")
	}
}

func TestWrapError_ChainedUnwrap(t *testing.T) {
	innermost := fmt.Errorf("root cause")
	middle := WrapError(ErrNetwork, "layer1", innermost)
	outer := WrapError(ErrLLM, "layer2", middle)

	if !errors.Is(outer, ErrLLM) {
		t.Error("outer should match ErrLLM")
	}

	// Unwrapping outer should give us middle.
	unwrapped := errors.Unwrap(outer)
	if unwrapped != middle {
		t.Error("unwrap outer should give middle")
	}

	// Check the error message contains all layers.
	msg := outer.Error()
	if !strings.Contains(msg, "layer2") || !strings.Contains(msg, "layer1") {
		t.Errorf("error message should chain: %q", msg)
	}
}
