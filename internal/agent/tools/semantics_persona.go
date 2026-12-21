// Code organization: part of package tools, split from semantics.go (~500-line cap).
package tools

import (
	"sort"
	"strings"
)

// personaGroup is one named band of the frozen persona tool surface (KOP-419).
//
// rank is persona relevance, lowest first, and it is the PRIMARY sort key. The order
// comes from the operator's own statement of what a personal assistant does:
// communications first, then look-ups, then booking, then ad hoc scheduling. Name is
// the tiebreaker inside a band. The pair (rank, name) gives every tool a stable slot,
// so adding a tool inserts it at one place and moves nothing else. That matters more
// here than anywhere else in the pipeline: the rendered tool schemas are the first
// bytes of the prompt, and any reordering clears the llama.cpp prefix cache exactly as
// a membership change would.
//
// Utilization frequency is deliberately NOT a sort key. A measured frequency changes
// as the agent is used, which would reorder the preamble and bust the cache the freeze
// exists to protect. Relevance is a fixed editorial judgement; frequency is not.
type personaGroup struct {
	name  string
	rank  int
	tools []string
}

// personaGroups is the editorial table of persona-relevant tools. Names are bare
// framework tool names. A name here that no registry provides is ignored at resolve
// time, so the table may list a tool a given build does not compile in.
//
// channel_send is the one outbound tool for the chat channels, Telegram among them.
// There is no per-platform send tool: one decision, one tool.
var personaGroups = []personaGroup{
	{
		name: "communications",
		rank: 1,
		tools: []string{
			"archive_mail",
			toolNameChannelSend,
			"draft_email",
			"get_channel_health",
			toolNameListMailFolders,
			"move_mail",
			toolNameReadInbox,
			"read_mail",
			toolNameSearchMail,
			toolNameSendEmail,
			"slack_add_reaction",
			"slack_join_channel",
			"slack_list_channels",
			"slack_list_users",
			"slack_open_dm",
			"slack_post_message",
			"slack_read_channel",
			"slack_read_thread",
			"slack_search_messages",
		},
	},
	{
		name: "lookups",
		rank: 2,
		tools: []string{
			toolNameHTTPFetch,
			"web_search",
		},
	},
	{
		name: "booking",
		rank: 3,
		tools: []string{
			"calendar_cancel_event",
			toolNameCalendarCreateEvent,
			"calendar_free_time",
			"calendar_list_events",
			"calendar_read_event",
			"calendar_update_event",
		},
	},
	{
		name: "scheduling",
		rank: 4,
		tools: []string{
			"cron",
		},
	},
	// The widen switch (KOP-419). This is the ONLY way an operator can declare that a
	// frozen persona may widen its own surface: the loop refuses a model-initiated widen
	// on a frozen surface that does not carry request_tools (see surfaceWidenAllowed),
	// and a frozen surface is built from these groups alone. Without this group the
	// freeze would be a fixed policy rather than an operator choice.
	//
	// It is NOT in communications, lookups, booking or scheduling. Those four describe
	// what a personal assistant does. This one describes what the operator permits the
	// agent to do to its own tool surface, which is a separate decision.
	//
	// Rank 5 is last on purpose. A persona that does not name this group renders exactly
	// the bytes it rendered before the group existed, so adding it breaks no prefix.
	{
		name: "tool_discovery",
		rank: 5,
		tools: []string{
			RequestToolsName,
			SearchCapabilitiesName,
		},
	},
}

// PersonaGroupNames returns every known persona group name, lowest rank first. It is
// the vocabulary an OS.toml [toolset] groups list draws from, and the list an operator
// advisory prints when a configured name matches nothing.
func PersonaGroupNames() []string {
	out := make([]string, 0, len(personaGroups))
	for _, g := range personaGroups {
		out = append(out, g.name)
	}
	return out
}

// PersonaToolNames resolves configured group names to the frozen tool-name list, in
// (group rank, name) order, with duplicates removed. It also reports the configured
// names that matched no group, so the caller can warn instead of silently shrinking
// the surface -- a typo in OS.toml must not look like a deliberately small persona.
//
// An empty or all-unknown groups list yields no names, which the pipeline reads as
// "no freeze configured" and falls back to the per-turn rank.
func PersonaToolNames(groups []string) (names []string, unknown []string) {
	byName := make(map[string]personaGroup, len(personaGroups))
	for _, g := range personaGroups {
		byName[g.name] = g
	}
	type ranked struct {
		rank int
		name string
	}
	var picked []ranked
	seen := make(map[string]struct{})
	for _, raw := range groups {
		key := strings.TrimSpace(strings.ToLower(raw))
		if key == "" {
			continue
		}
		g, ok := byName[key]
		if !ok {
			unknown = append(unknown, raw)
			continue
		}
		for _, t := range g.tools {
			if _, dup := seen[t]; dup {
				continue
			}
			seen[t] = struct{}{}
			picked = append(picked, ranked{rank: g.rank, name: t})
		}
	}
	sort.Slice(picked, func(i, j int) bool {
		if picked[i].rank != picked[j].rank {
			return picked[i].rank < picked[j].rank
		}
		return picked[i].name < picked[j].name
	})
	names = make([]string, 0, len(picked))
	for _, p := range picked {
		names = append(names, p.name)
	}
	return names, unknown
}
