package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }

// With no [memory.retention] section the loaded config must carry today's hard-coded values.
// WHY: the thresholds became config in KOP-286, and an operator who never touches them must see
// no change in what is demoted, pruned or decayed.
func TestMemoryRetention_DefaultsPinned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load empty config: %v", err)
	}
	r := cfg.Memory.Retention
	if r.DecayFactor != 0.995 || r.DecayFloor != 0.1 || r.ColdDays != 90 || r.StaleDays != 45 {
		t.Fatalf("defaults = %+v, want decay_factor 0.995, decay_floor 0.1, cold_days 90, stale_days 45", r)
	}
	if len(r.Overrides) != 0 {
		t.Fatalf("overrides = %+v, want none by default", r.Overrides)
	}
}

// An app pins its project decisions so they never age out. The TOML form must round-trip with
// unset override fields staying nil (inherit) and an explicit 0 staying distinguishable.
func TestMemoryRetention_TOMLOverrideRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	body := `
[memory.retention]
cold_days = 120

[[memory.retention.override]]
tier = "semantic"
category = "decision"
cold_days = 0
decay_factor = 1.0
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	r := cfg.Memory.Retention
	if r.ColdDays != 120 || r.StaleDays != 45 {
		t.Fatalf("global = cold %d stale %d, want 120 and the 45 default", r.ColdDays, r.StaleDays)
	}
	if len(r.Overrides) != 1 {
		t.Fatalf("overrides = %+v, want 1", r.Overrides)
	}
	o := r.Overrides[0]
	if o.ColdDays == nil || *o.ColdDays != 0 {
		t.Fatalf("cold_days = %v, want explicit 0", o.ColdDays)
	}
	if o.StaleDays != nil || o.DecayFloor != nil {
		t.Fatalf("unset fields must stay nil (inherit): stale=%v floor=%v", o.StaleDays, o.DecayFloor)
	}
	if o.DecayFactor == nil || *o.DecayFactor != 1.0 {
		t.Fatalf("decay_factor = %v, want 1.0", o.DecayFactor)
	}
}

// Every misconfiguration the ticket names is a validation error, never a silent clamp.
func TestMemoryRetention_Validation(t *testing.T) {
	ov := func(o MemoryRetentionOverride) []MemoryRetentionOverride { return []MemoryRetentionOverride{o} }
	sem := func(mut func(*MemoryRetentionOverride)) []MemoryRetentionOverride {
		o := MemoryRetentionOverride{Tier: MemoryTierSemantic.String(), Category: "decision"}
		mut(&o)
		return ov(o)
	}
	tests := []struct {
		name string
		mut  func(*MemoryRetentionConfig)
		want string // substring of the error; "" = valid
	}{
		{"valid override", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.ColdDays = intPtr(0); o.DecayFactor = floatPtr(1) })
		}, ""},
		{"valid episodic override", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Tier: MemoryTierEpisodic.String(), Category: "fact", StaleDays: intPtr(0)})
		}, ""},
		{"negative global cold_days", func(r *MemoryRetentionConfig) { r.ColdDays = -1 }, "cold_days"},
		{"negative global stale_days", func(r *MemoryRetentionConfig) { r.StaleDays = -1 }, "stale_days"},
		{"global decay_factor zero", func(r *MemoryRetentionConfig) { r.DecayFactor = 0 }, "decay_factor"},
		{"global decay_factor above 1", func(r *MemoryRetentionConfig) { r.DecayFactor = 1.01 }, "decay_factor"},
		{"global decay_floor below 0", func(r *MemoryRetentionConfig) { r.DecayFloor = -0.1 }, "decay_floor"},
		{"global decay_floor above 1", func(r *MemoryRetentionConfig) { r.DecayFloor = 1.1 }, "decay_floor"},
		{"negative override cold_days", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.ColdDays = intPtr(-1) })
		}, "cold_days"},
		{"negative override stale_days", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.StaleDays = intPtr(-5) })
		}, "stale_days"},
		{"override decay_factor zero", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.DecayFactor = floatPtr(0) })
		}, "decay_factor"},
		{"override decay_factor above 1", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.DecayFactor = floatPtr(1.5) })
		}, "decay_factor"},
		{"override decay_floor out of range", func(r *MemoryRetentionConfig) {
			r.Overrides = sem(func(o *MemoryRetentionOverride) { o.DecayFloor = floatPtr(2) })
		}, "decay_floor"},
		{"unknown tier", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Tier: "procedural", Category: "x"})
		}, "tier"},
		{"empty tier", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Category: "x"})
		}, "tier"},
		{"empty category", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Tier: MemoryTierSemantic.String()})
		}, "category"},
		{"duplicate tier and category", func(r *MemoryRetentionConfig) {
			r.Overrides = []MemoryRetentionOverride{
				{Tier: MemoryTierSemantic.String(), Category: "decision"},
				{Tier: MemoryTierSemantic.String(), Category: "decision"},
			}
		}, "duplicate"},
		{"decay_factor on episodic", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Tier: MemoryTierEpisodic.String(), Category: "fact", DecayFactor: floatPtr(1)})
		}, "episodic"},
		{"decay_floor on episodic", func(r *MemoryRetentionConfig) {
			r.Overrides = ov(MemoryRetentionOverride{Tier: MemoryTierEpisodic.String(), Category: "fact", DecayFloor: floatPtr(0.2)})
		}, "episodic"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.mut(&cfg.Memory.Retention)
			err := cfg.Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "memory.retention") || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want error naming memory.retention and %q, got %v", tt.want, err)
			}
		})
	}
}
