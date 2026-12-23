package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestConfigSurface_EveryFieldHasProductionConsumer is the KOP-213 ratchet:
// it walks every exported leaf field of core.Config and verifies that at least
// one non-test Go file outside config defaults/validation/schema/reporting
// references the field selector.
//
// An unread field silently accepts operator input and does nothing. New fields
// must have a live consumer (or a documented advisory reason). Pre-existing
// inert fields are frozen in configFieldInertBaseline; when one is wired or
// deleted, remove it from the baseline (the test fails on stale entries so the
// baseline only shrinks).
func TestConfigSurface_EveryFieldHasProductionConsumer(t *testing.T) {
	root := filepath.Join("..", "..")
	usedSelectors := collectProductionSelectors(t, root)

	var fields []configLeafField
	collectConfigLeafFields(reflect.TypeOf(Config{}), "", &fields)
	if len(fields) == 0 {
		t.Fatal("collected zero fields from core.Config")
	}

	fieldSet := make(map[string]configLeafField, len(fields))
	var unread []string
	var staleBaseline []string
	for _, f := range fields {
		fieldSet[f.path] = f
		if usedSelectors[f.goName] {
			if _, inBaseline := configFieldInertBaseline[f.path]; inBaseline {
				staleBaseline = append(staleBaseline, f.path)
			}
			continue
		}
		if _, allowed := configFieldAdvisoryAllowlist[f.path]; allowed {
			continue
		}
		if _, inBaseline := configFieldInertBaseline[f.path]; inBaseline {
			continue
		}
		unread = append(unread, f.path+" ("+f.goName+")")
	}
	for path := range configFieldInertBaseline {
		if _, exists := fieldSet[path]; !exists {
			staleBaseline = append(staleBaseline, path+" (removed from core.Config)")
		}
	}

	sort.Strings(unread)
	sort.Strings(staleBaseline)
	if len(unread) > 0 {
		t.Errorf("core.Config has %d new unread field(s) with no non-test consumer (KOP-213):\n  %s\nWire a live consumer, delete the dead key, or document an explicit advisory reason.",
			len(unread), strings.Join(unread, "\n  "))
	}
	if len(staleBaseline) > 0 {
		t.Errorf("configFieldInertBaseline has %d stale entry/entries (now consumed or deleted — remove them to ratchet down):\n  %s",
			len(staleBaseline), strings.Join(staleBaseline, "\n  "))
	}
}

type configLeafField struct {
	path   string
	goName string
}

func collectConfigLeafFields(typ reflect.Type, prefix string, out *[]configLeafField) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < typ.NumField(); i++ {
		sf := typ.Field(i)
		if !sf.IsExported() {
			continue
		}
		tomlName := strings.Split(sf.Tag.Get("toml"), ",")[0]
		if tomlName == "-" {
			continue
		}
		if tomlName == "" {
			tomlName = strings.ToLower(sf.Name)
		}
		fullPath := tomlName
		if prefix != "" {
			fullPath = prefix + "." + tomlName
		}
		ft := sf.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && strings.HasPrefix(ft.PkgPath(), "kopos/") {
			collectConfigLeafFields(ft, fullPath, out)
			continue
		}
		*out = append(*out, configLeafField{path: fullPath, goName: sf.Name})
	}
}

func collectProductionSelectors(t *testing.T, repoRoot string) map[string]bool {
	t.Helper()
	selectors := make(map[string]bool, 512)
	fset := token.NewFileSet()
	for _, dir := range []string{"internal", "cmd"} {
		base := filepath.Join(repoRoot, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel := filepath.ToSlash(path)
			if strings.Contains(rel, "internal/configstate/") || strings.Contains(rel, "internal/productknowledge/") {
				return nil
			}
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				return nil
			}
			inCoreConfig := strings.Contains(rel, "internal/core/config_")
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if inCoreConfig && isConfigBoilerplateFunc(fn.Name.Name) {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel != nil {
						selectors[sel.Sel.Name] = true
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	return selectors
}

func isConfigBoilerplateFunc(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "default") ||
		strings.HasPrefix(lower, "validate") ||
		strings.HasPrefix(lower, "repair") ||
		strings.HasPrefix(lower, "heal") ||
		strings.HasPrefix(lower, "apply") ||
		strings.HasPrefix(lower, "merge")
}

// configFieldAdvisoryAllowlist documents core.Config fields that are intentionally
// advisory, deprecated compatibility keys, or read only via reflection/serialization.
var configFieldAdvisoryAllowlist = map[string]string{
	"memory.expected_embedder_runtime": "Decommissioned Ollama version-pinning key retained for backwards-compatible config loading.",
}

// configFieldInertBaseline freezes pre-existing core.Config fields that had no
// non-test production consumer when KOP-213 landed. This list must only shrink:
// never add new keys here; wire or retire existing entries over time.
var configFieldInertBaseline = map[string]struct{}{
	"a2a.require_on_chain_identity":                        {},
	"abuse.quarantine_threshold":                           {},
	"abuse.slowdown_threshold":                             {},
	"abuse.window_minutes":                                 {},
	"agent.composition_policy":                             {},
	"agent.delegation_min_complexity":                      {},
	"agent.delegation_min_utility_margin":                  {},
	"agent.log_format":                                     {},
	"agent.max_output_retries":                             {},
	"agent.output_validation_policy":                       {},
	"agent.output_validation_sample_rate":                  {},
	"agent.retirement_min_delegations":                     {},
	"agent.retirement_success_threshold":                   {},
	"agent.skill_creation_rigor":                           {},
	"agent.specialist_creation_requires_approval":          {},
	"channels.discord.application_id":                      {},
	"channels.email.imap_idle_enabled":                     {},
	"channels.telegram.webhook_mode":                       {},
	"channels.telegram.webhook_path":                       {},
	"circuit_breaker.cooldown_seconds":                     {},
	"circuit_breaker.max_cooldown_seconds":                 {},
	"classifier.confidence_threshold":                      {},
	"context.hard_clear_ratio":                             {},
	"context.preserve_recent":                              {},
	"context.soft_trim_ratio":                              {},
	"context_budget.channel_minimum":                       {},
	"daemon.auto_restart":                                  {},
	"devices.pairing_enabled":                              {},
	"digest.min_turns":                                     {},
	"discovery.mdns_enabled":                               {},
	"dkim.require_valid":                                   {},
	"heartbeat.discovery_interval_seconds":                 {},
	"heartbeat.session_interval_seconds":                   {},
	"learning.max_learned_skills":                          {},
	"learning.min_sequence_length":                         {},
	"learning.min_success_ratio":                           {},
	"learning.priority_boost_on_success":                   {},
	"learning.priority_decay_on_failure":                   {},
	"matrix.device_display_name":                           {},
	"matrix.device_store_path":                             {},
	"memory.similarity_threshold":                          {},
	"models.routing.confidence_threshold":                  {},
	"models.routing.estimated_output_tokens":               {},
	"models.routing.max_fallback_attempts":                 {},
	"models.stream_by_default":                             {},
	"models.tiered_inference.escalation_latency_budget_ms": {},
	"multimodal.audio_enabled":                             {},
	"multimodal.auto_transcribe_audio":                     {},
	"multimodal.transcription_model":                       {},
	"obsidian.auto_sync_interval_seconds":                  {},
	"obsidian.sync_on_start":                               {},
	"security.interpreter_allow":                           {},
	"security.script_fs_confinement":                       {},
	"server.cron_max_concurrency":                          {},
	"server.per_actor_rate_limit_requests":                 {},
	"server.per_ip_rate_limit_requests":                    {},
	"server.rate_limit_requests":                           {},
	"server.rate_limit_window_secs":                        {},
	"session.reset_schedule":                               {},
	"session.scope_mode":                                   {},
	"session.ttl_seconds":                                  {},
	"tier_adapt.t1_condense_turns":                         {},
	"tier_adapt.t1_strip_system":                           {},
	"tier_adapt.t2_default_preamble":                       {},
	"tier_adapt.t3_t4_passthrough":                         {},
	"treasury.revenue_swap.chains":                         {},
	"treasury.revenue_swap.default_chain":                  {},
	"treasury.revenue_swap.target_symbol":                  {},
	"update.check_interval_hours":                          {},
	"workspace.index_on_start":                             {},
	"workspace.indexing_enabled":                           {},
	"workspace.soul_versioning":                            {},
	"workspace.watch_for_changes":                          {},
}
