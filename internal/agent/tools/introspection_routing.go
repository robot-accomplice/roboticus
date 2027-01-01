package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/llm"
)

// RoutingStatusProvider is the narrow read-only seam GetRoutingStatusTool reads
// from the LLM service (*llm.Service satisfies it).
type RoutingStatusProvider interface {
	Primary() string
	Fallbacks() []string
	ChatHostBackend() string
	Status() []llm.ProviderStatus
}

// GetRoutingStatusTool lets the agent inspect its own live model routing
// configuration, local chat host backend, and provider circuit-breaker states
// (read-only, KOP-73).
type GetRoutingStatusTool struct {
	provider RoutingStatusProvider
}

// NewGetRoutingStatusTool creates a read-only routing diagnostics tool.
func NewGetRoutingStatusTool(provider RoutingStatusProvider) *GetRoutingStatusTool {
	return &GetRoutingStatusTool{provider: provider}
}

func (t *GetRoutingStatusTool) Name() string { return "get_routing_status" }

func (t *GetRoutingStatusTool) Risk() RiskLevel { return RiskSafe }

func (t *GetRoutingStatusTool) Description() string {
	return "Inspect live model routing configuration, local chat host backend, and provider circuit-breaker health (read-only). Takes no arguments."
}

func (t *GetRoutingStatusTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t *GetRoutingStatusTool) Execute(_ context.Context, _ string, _ *Context) (*Result, error) {
	if t.provider == nil {
		return &Result{Output: "Routing status is unavailable.", Source: "builtin"}, nil
	}

	var b strings.Builder
	primary := strings.TrimSpace(t.provider.Primary())
	if primary == "" {
		primary = "(none)"
	}
	fmt.Fprintf(&b, "Primary model: %s\n", primary)

	fallbacks := t.provider.Fallbacks()
	if len(fallbacks) > 0 {
		fmt.Fprintf(&b, "Fallbacks (%d): %s\n", len(fallbacks), strings.Join(fallbacks, ", "))
	} else {
		b.WriteString("Fallbacks: none\n")
	}

	if backend := strings.TrimSpace(t.provider.ChatHostBackend()); backend != "" {
		fmt.Fprintf(&b, "Local chat host backend: %s\n", backend)
	}

	statuses := append([]llm.ProviderStatus(nil), t.provider.Status()...)
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Name < statuses[j].Name })
	if len(statuses) == 0 {
		b.WriteString("Providers: none registered")
	} else {
		fmt.Fprintf(&b, "Providers (%d):\n", len(statuses))
		for _, st := range statuses {
			locality := "cloud"
			if st.IsLocal {
				locality = "local"
			}
			extra := ""
			if st.CreditTripped {
				extra = " [credit_tripped]"
			}
			fmt.Fprintf(&b, "- %s (%s, %s): breaker=%s health=%s%s\n",
				st.Name, locality, st.Format, st.State.String(), st.HealthState, extra)
		}
	}

	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}
