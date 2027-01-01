package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/plugin"
)

// Registry manages available tools for an agent.
//
// v1.0.6: the Registry now also tracks a ToolDescriptor per tool
// (lazily populated) to support semantic tool search — ranking tools
// by cosine similarity to the current query embedding and pruning to
// fit a token budget. See tool_search.go for the ranking pipeline and
// the v1.0.6 Rust-parity closure (the Rust implementation).
//
// Lifecycle of descriptors:
//  1. Register(tool) — creates a descriptor with nil embedding.
//  2. EmbedDescriptors(ctx, ec) — batch-embeds all descriptors' names
//     + descriptions via the embedding client. Called once at daemon
//     startup after all tools are registered and the embedding client
//     is ready. Idempotent: re-calling refreshes stale embeddings.
//  3. Descriptors() — returns the cached slice (may have nil embeddings
//     if step 2 was skipped or failed; the ranker handles that
//     gracefully — see RankTools).
type Registry struct {
	mu          sync.RWMutex
	tools       map[string]Tool
	descriptors map[string]*ToolDescriptor // parallel cache; keyed by tool name
	order       []string                   // stable registration order
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{
		tools:       make(map[string]Tool),
		descriptors: make(map[string]*ToolDescriptor),
	}
}

// Register adds a tool. Overwrites if a tool with the same name exists.
// A ToolDescriptor is created in the same call with an initial token
// cost estimate (name + description + parameter-schema length) and a
// nil embedding; the embedding is filled in later via
// EmbedDescriptors.
func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name()]; !exists {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t

	// Token cost: rough estimate of the full tool-def payload
	// injected into an LLM request (name + description + params JSON).
	// Uses the shared estimator for consistency with context builder.
	costText := t.Name() + "\n" + t.Description() + "\n" + string(t.ParameterSchema())
	source, server := classifyToolSource(t)
	r.descriptors[t.Name()] = &ToolDescriptor{
		Name:        t.Name(),
		Description: t.Description(),
		TokenCost:   llm.EstimateTokens(costText),
		Source:      source,
		MCPServer:   server,
		// Embedding intentionally left nil; EmbedDescriptors fills it.
	}
}

// classifyToolSource returns the provenance of t and (for MCP tools)
// the backing server name. Uses a type assertion on the concrete
// McpBridgeTool type since that's the single entry point for MCP
// bridging — not every operator-defined Tool will expose a Source()
// method, and adding one to the interface would be a breaking
// change for plugin authors.
func classifyToolSource(t Tool) (ToolSource, string) {
	if bridge, ok := t.(*McpBridgeTool); ok {
		return ToolSourceMCP, bridge.serverName
	}
	if _, ok := t.(*PluginBridgeTool); ok {
		return ToolSourcePlugin, ""
	}
	return ToolSourceBuiltIn, ""
}

// EmbedDescriptors batch-embeds every registered tool's (name + "\n" +
// description) via ec and caches the result on the descriptor. Called
// once at daemon startup after all tools (builtins, plugins, MCP
// bridges) are registered.
//
// Behavior on failure: individual embedding failures are logged at
// DEBUG and leave the descriptor's Embedding nil — the ranker scores
// nil-embedded tools at 0 and relies on AlwaysInclude to pin essential
// tools into the selection. A wholesale EmbeddingClient failure logs
// at WARN and returns the error; the registry remains usable (just
// without embeddings, which degrades ranking quality but preserves
// always-include behavior).
//
// Idempotent: callers can re-invoke to refresh stale embeddings after
// plugin hot-reload or similar runtime changes.
func (r *Registry) EmbedDescriptors(ctx context.Context, ec *llm.EmbeddingClient) error {
	if ec == nil {
		log.Debug().Msg("tool_search: no embedding client; tool descriptors will rank at 0")
		return nil
	}

	r.mu.RLock()
	names := make([]string, 0, len(r.descriptors))
	texts := make([]string, 0, len(r.descriptors))
	for name, d := range r.descriptors {
		names = append(names, name)
		texts = append(texts, d.Name+"\n"+d.Description)
	}
	r.mu.RUnlock()

	if len(texts) == 0 {
		return nil
	}

	embeddings, err := ec.Embed(ctx, texts, llm.TaskSearchDocument)
	if err != nil {
		log.Warn().Err(err).Int("tool_count", len(texts)).
			Msg("tool_search: batch embedding failed; tools will rank at 0 (always_include still honored)")
		return err
	}
	if len(embeddings) != len(texts) {
		log.Warn().Int("expected", len(texts)).Int("got", len(embeddings)).
			Msg("tool_search: embedding count mismatch; skipping descriptor update")
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for i, name := range names {
		if d, ok := r.descriptors[name]; ok {
			d.Embedding = embeddings[i]
		}
	}
	log.Info().Int("count", len(names)).
		Msg("tool_search: tool descriptors embedded for ranking")
	return nil
}

// Descriptors returns a snapshot of the current tool descriptors.
// Safe to call concurrently with Register / EmbedDescriptors. Nil
// embeddings are possible (tool registered after embedding pass, or
// embedding call failed) — the ranker handles that.
//
// The returned slice is a shallow copy; descriptor pointers alias
// the registry's cache so ranking results reflect subsequent
// EmbedDescriptors updates, but mutating the slice header doesn't
// affect the registry.
func (r *Registry) Descriptors() []*ToolDescriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ToolDescriptor, 0, len(r.descriptors))
	for _, name := range r.order {
		if d, ok := r.descriptors[name]; ok {
			out = append(out, d)
		}
	}
	return out
}

// Get returns a tool by name, or nil if not found.
func (r *Registry) Get(name string) Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tools[name]
}

// Unregister removes a tool and its descriptor from the registry.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tools, name)
	delete(r.descriptors, name)
	for i, existing := range r.order {
		if existing == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// SyncPluginTools refreshes plugin-backed bridge tools from the live plugin registry.
func (r *Registry) SyncPluginTools(pluginReg *plugin.Registry) int {
	return RegisterPluginTools(r, pluginReg)
}

// List returns all registered tools.
func (r *Registry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]Tool, 0, len(r.tools))
	for _, name := range r.order {
		if t, ok := r.tools[name]; ok {
			result = append(result, t)
		}
	}
	return result
}

// Names returns the names of all registered tools.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := append([]string(nil), r.order...)
	return names
}

// memoryRecallFloor names the memory tools that must always be resident-native
// and directly callable, independent of operator AlwaysInclude config. Memory
// recall is a first-class capability at all times; it is never demoted into the
// catalog/hydration band.
var memoryRecallFloor = []string{toolNameRecallMemory, "get_memory_stats"}

// MemoryRecallFloor returns the always-resident memory-recall tool names.
func MemoryRecallFloor() []string {
	return append([]string(nil), memoryRecallFloor...)
}

// mandatoryToolFloor names the tools that must be on the surface of EVERY turn,
// never prunable by the turn-policy envelope classifier (firm operator invariant):
// request_tools is the agent's only escape hatch to widen a starved surface, and
// recall_memory is the agent's access to its own memory. Denying request_tools
// makes starvation unrecoverable; pruning recall_memory loses memory mid-task.
// search_capabilities is how the agent checks its catalog before it declines
// (KOP-407); without it a disabled skill or an unloaded tool reads as missing.
var mandatoryToolFloor = []string{"request_tools", toolNameRecallMemory, SearchCapabilitiesName}

// MandatoryToolFloor returns the hard tool-surface floor (request_tools,
// recall_memory, search_capabilities) that no envelope/policy may drop.
func MandatoryToolFloor() []string {
	return append([]string(nil), mandatoryToolFloor...)
}

// NamesWithDescriptions returns (name, description) pairs for all registered tools.
func (r *Registry) NamesWithDescriptions() [][2]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	pairs := make([][2]string, 0, len(r.tools))
	for _, name := range r.order {
		if t, ok := r.tools[name]; ok {
			pairs = append(pairs, [2]string{t.Name(), t.Description()})
		}
	}
	return pairs
}

// DefFor returns the llm.ToolDef for a single registered tool by name, built
// identically to ToolDefs(). Zero value if the tool is not registered.
func (r *Registry) DefFor(name string) llm.ToolDef {
	t := r.Get(name)
	if t == nil {
		return llm.ToolDef{}
	}
	return llm.ToolDef{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  wireSchema(t.ParameterSchema()),
		},
	}
}

// ResolveName maps a requested tool name to a registered canonical name. An
// exact registration wins; otherwise a bare name resolves to the unique
// namespaced MCP tool ending in "__<name>" (models reference MCP tools by their
// bare suffix, but they register as mcp__server__tool). Returns "" when the name
// is unknown or ambiguous across servers, so request_tools never hydrates the
// wrong tool.
func (r *Registry) ResolveName(name string) string {
	if r.Get(name) != nil {
		return name
	}
	return resolveToolNameBySuffix(name, r.Names())
}

// ToolDefs returns LLM-compatible tool definitions for all registered tools.
func (r *Registry) ToolDefs() []llm.ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	defs := make([]llm.ToolDef, 0, len(r.tools))
	for _, name := range r.order {
		if t, ok := r.tools[name]; ok {
			defs = append(defs, llm.ToolDef{
				Type: "function",
				Function: llm.ToolFuncDef{
					Name:        t.Name(),
					Description: t.Description(),
					Parameters:  wireSchema(t.ParameterSchema()),
				},
			})
		}
	}
	return defs
}

// wireSchema returns a tool's parameter schema in the form the provider request carries.
// Tools declare schemas as indented JSON literals, and json.Marshal compacts a
// json.RawMessage, so the indentation never reaches the model. Every reader of
// ToolDef.Parameters (the context budget, the footprint report, the surface digest) must
// see the wire bytes, or it charges for whitespace the model never receives. A schema
// that is not valid JSON is returned unchanged: the request marshal rejects it, loudly.
func wireSchema(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	return buf.Bytes()
}

// alwaysExcludedChildTools are structurally removed from every child subagent registry
// regardless of allow-list so depth-1 delegation cannot recurse or mint new subagents.
var alwaysExcludedChildTools = map[string]bool{
	"orchestrate-subagents": true,
	"compose-subagent":      true,
}

// defaultExcludedUnscopedChildTools are excluded when a subagent has an unset (nil)
// allow-list, preventing unscoped child loops from sending outbound messages or
// scheduling cron jobs unless explicitly granted in allowed_tools.
var defaultExcludedUnscopedChildTools = map[string]bool{
	toolNameSendEmail:            true,
	toolNameChannelSend:          true,
	"slack_post_message":    true,
	"slack_react":           true,
	toolNameCalendarCreateEvent: true,
	"calendar_update_event": true,
	"calendar_delete_event": true,
	"cron":                  true,
	"schedule_task":         true,
}

// FilterForSubagent returns a new Registry containing only the tools a child subagent
// may invoke (KOP-314):
//   - If allowedTools != nil (including empty slice): only tools explicitly listed in
//     allowedTools are included, minus alwaysExcludedChildTools.
//   - If allowedTools == nil (unset): all parent tools are included except
//     alwaysExcludedChildTools and defaultExcludedUnscopedChildTools.
func (r *Registry) FilterForSubagent(allowedTools []string) *Registry {
	child := NewRegistry()
	if r == nil {
		return child
	}
	var allowSet map[string]bool
	if allowedTools != nil {
		allowSet = make(map[string]bool, len(allowedTools))
		for _, name := range allowedTools {
			allowSet[name] = true
		}
	}

	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range r.order {
		if alwaysExcludedChildTools[name] {
			continue
		}
		if allowSet != nil {
			if !allowSet[name] {
				continue
			}
		} else if defaultExcludedUnscopedChildTools[name] {
			continue
		}
		t, ok := r.tools[name]
		if !ok {
			continue
		}
		child.tools[name] = t
		child.order = append(child.order, name)
		if d, ok := r.descriptors[name]; ok && d != nil {
			copied := *d
			child.descriptors[name] = &copied
		}
	}
	return child
}
