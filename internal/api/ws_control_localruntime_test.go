package api

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// The happy-path write (core.SetLocalChatHostModel) is covered by
// config_local_chat_host_test; here we lock the handler's catalog lookup + error
// contract without touching any config path (the unknown-model branch returns
// before the write, so it needs no store — and crucially never escapes to prod).
func TestLocalChatHostSet_UnknownModel(t *testing.T) {
	cmd := ControlCommand{Command: controlLocalChatHostSet, Patch: map[string]any{"id": "no-such-model", "request_id": "r1"}}
	msg := handleLocalChatHostSetControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "local_runtime.set_model.error" {
		t.Fatalf("unknown model should error, got type %q", msg.Type)
	}
}

func TestLocalChatHostSet_KnownModelNeedsStore(t *testing.T) {
	// A real catalog id passes the lookup; with no store it must fail closed at the
	// store check (never panic, never silently no-op).
	floor := llm.FloorChatModel()
	cmd := ControlCommand{Command: controlLocalChatHostSet, Patch: map[string]any{"id": floor.ID, "request_id": "r2"}}
	msg := handleLocalChatHostSetControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "local_runtime.set_model.error" {
		t.Fatalf("nil store should fail closed, got type %q", msg.Type)
	}
}

func TestModelSetOrder_RequiresPrimary(t *testing.T) {
	cmd := ControlCommand{Command: controlModelSetOrder, Patch: map[string]any{"fallbacks": []any{"a", "b"}, "request_id": "r3"}}
	msg := handleModelSetOrderControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "models.routing.set_order.error" {
		t.Fatalf("missing primary should error, got type %q", msg.Type)
	}
}

func TestModelSetOrder_NeedsStore(t *testing.T) {
	cmd := ControlCommand{Command: controlModelSetOrder, Patch: map[string]any{"primary": "deepseek/deepseek-v4-pro", "request_id": "r4"}}
	msg := handleModelSetOrderControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "models.routing.set_order.error" {
		t.Fatalf("nil store should fail closed, got type %q", msg.Type)
	}
}

func TestCatalogSearch_RequiresQuery(t *testing.T) {
	cmd := ControlCommand{Command: controlCatalogSearch, Patch: map[string]any{"request_id": "c1"}}
	msg := handleCatalogSearchControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "models.catalog.search.error" {
		t.Fatalf("missing query should error, got type %q", msg.Type)
	}
}

func TestCatalogInstall_RequiresRepo(t *testing.T) {
	cmd := ControlCommand{Command: controlCatalogInstall, Patch: map[string]any{"request_id": "c2"}}
	msg := handleCatalogInstallControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "models.catalog.install.error" {
		t.Fatalf("missing repo should error, got type %q", msg.Type)
	}
}

func TestCatalogInstall_NeedsStore(t *testing.T) {
	cmd := ControlCommand{Command: controlCatalogInstall, Patch: map[string]any{"repo": "bartowski/Qwen2.5-1.5B-Instruct-GGUF", "request_id": "c3"}}
	msg := handleCatalogInstallControl(context.Background(), WSHandlerDeps{}, cmd)
	if msg.Type != "models.catalog.install.error" {
		t.Fatalf("nil store should fail closed, got type %q", msg.Type)
	}
}

func TestComparisonRunExercise_RequiresModel(t *testing.T) {
	cmd := ControlCommand{Command: controlComparisonRunExercise, Patch: map[string]any{"request_id": "r5"}}
	msg := handleComparisonRunExerciseControl(WSHandlerDeps{}, cmd)
	if msg.Type != "models.comparison.run_exercise.error" {
		t.Fatalf("missing model should error, got type %q", msg.Type)
	}
}

func TestComparisonRunExercise_NeedsRunner(t *testing.T) {
	// A model is given but no pipeline/store -> must fail closed before spawning a run.
	cmd := ControlCommand{Command: controlComparisonRunExercise, Patch: map[string]any{"model": "deepseek/deepseek-v4-pro", "request_id": "r6"}}
	msg := handleComparisonRunExerciseControl(WSHandlerDeps{}, cmd)
	if msg.Type != "models.comparison.run_exercise.error" {
		t.Fatalf("nil runner should fail closed, got type %q", msg.Type)
	}
}
