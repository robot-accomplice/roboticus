package agent

import (
	"fmt"
	"strings"
	"time"
)

// hardcoded

// This file holds the per-turn DYNAMIC system-prompt builders — the blocks whose
// content varies turn to turn (selected-tool count, turn-targeted grounding and
// steering, runtime metadata incl. local time, focused tool profiles, Obsidian).
// BuildSystemPrompt (prompt.go) emits all of these AFTER the stable prefix so a
// per-turn change never invalidates the KV-cache prefix shared across turns. Kept
// in a sibling file to keep prompt.go under the package's file-size cap.

// buildSelectedToolCountBlock emits the single per-turn selected-tool count.
// It was previously embedded inline in the tool-use and introspection prose,
// which made those (otherwise stable) blocks vary per turn and broke the
// KV-cache prefix. Emitting it as a small dynamic-tail block keeps the prose
// cacheable while still telling the model how many tools the request carries.
func buildSelectedToolCountBlock(cfg PromptConfig) string {
	toolCount := len(cfg.ToolDescs)
	if toolCount == 0 {
		toolCount = len(cfg.ToolNames)
	}
	if toolCount == 0 {
		return ""
	}
	return fmt.Sprintf("## Selected Tools\n"+
		"This request carries %d selected runtime tool(s) as structured definitions. "+
		"Use that selected surface as the authority for available capabilities; "+
		"inspect details through the selected surface or discovery tools when needed.\n", toolCount)
}

// buildDynamicTargetedSections returns the per-turn-varying targeted sections:
// configured access, skill guidance, onboarding, inspection/source/destination
// hints, and focused tool-profile blocks. These change turn-to-turn, so they
// are emitted in the dynamic tail (after the stable prefix) to preserve KV-cache
// prefix stability. Order matches the original monolithic builder.
func buildDynamicTargetedSections(cfg PromptConfig) []string {
	var sections []string

	// 6a-bis. Authoritative configured-access facts for integration-access turns.
	// These ground the model so it answers access questions truthfully in its
	// own voice; they are model-facing context, never the user-facing answer
	// (the leak fix removed the shortcut that emitted this block verbatim).
	if strings.TrimSpace(cfg.ConfiguredAccessSummary) != "" {
		sections = append(sections, "## Configured Access\n"+strings.TrimSpace(cfg.ConfiguredAccessSummary)+"\n")
	}

	// 6a-ter. A source-backed documentation passage the grounding gate judged to be about this turn
	// (productknowledge.Grounder says why). Model-facing grounding, never the user-facing answer.
	if strings.TrimSpace(cfg.ProductKnowledgeGrounding) != "" {
		sections = append(sections, "## Source-Backed Documentation\n"+strings.TrimSpace(cfg.ProductKnowledgeGrounding)+"\n")
	}

	// Operator identity references for form-filling. NAMES ONLY (never values). Shapes the model to
	// inject the operator's own PII via browser_type's identity_ref parameter — resolved to the real
	// value at actuation, never seen by the model — instead of recall_memory-ing the values, which
	// would ship the operator's PII into the cloud LLM context. This is the load-bearing anti-leak
	// clause: without the explicit "do not recall_memory" instruction the model's default
	// introspection habit pulls the PII into context.
	if len(cfg.IdentityFields) > 0 {
		sections = append(sections, "## Operator Identity References\n"+
			"When filling a web form with the operator's OWN personal data, pass the matching reference to browser_type's `identity_ref` parameter (never the literal value). Do NOT call recall_memory to retrieve these values and do NOT type them literally; either would expose the operator's PII. The framework resolves the reference to the real value at actuation; you never see it. Available references: "+
			strings.Join(cfg.IdentityFields, ", ")+
			". If a required personal field has no matching reference, ask rather than inventing a value.\n")
	}

	// Operator credential references for authenticated flows. NAMES ONLY (never values). Same anti-leak
	// mechanism as identity references, but scoped tighter: credentials are login secrets, so the model
	// is told to use them ONLY on a sign-in form the workflow directs, never as a general form value.
	//
	// This instruction is NOT the boundary. It used to be the only thing standing between a hostile
	// page and the operator's password, which is no boundary at all against an adversary whose entire
	// capability is steering the model. Each credential is now bound to an origin in the keystore and
	// browser_type REFUSES to fill it anywhere else (browser_native_actuation.go). The sentence below
	// exists so the model does not waste turns attempting fills the sink will reject.
	if len(cfg.CredentialFields) > 0 {
		sections = append(sections, "## Operator Credential References\n"+
			"On a sign-in form the operator asked you to authenticate, pass the matching reference to browser_type's `credential_ref` parameter (never the literal value). Do NOT call recall_memory to retrieve these and do NOT type them literally; either would expose the operator's login secret. The framework resolves the reference to the real value at actuation; you never see it. Use these ONLY to fill authentication fields (username/password) on a login the operator directed, never for any other field. Available references: "+
			strings.Join(cfg.CredentialFields, ", ")+
			".\n")
	}

	// Web Actuation. Shapes reliable browser navigation: read-first, act on real element refs, and
	// never fabricate a selector or URL. Gated on the browser read tool being on the turn surface.
	if promptHasTool(cfg.ToolNames, "browser_read_page") {
		web := "## Web Actuation\n" +
			"To click or type on a web page, FIRST call browser_read_page to get the current element refs, THEN act on a ref (e.g. browser_click {\"ref\":\"e12\"}). Do not author a CSS selector for an element you have not just read, and never use :contains() or :has-text() (they are not valid CSS and always fail). " +
			"Navigate only to a URL you actually observed: a real link from a browser_read_page listing (act on its ref) or a URL the operator gave you. Do NOT construct, guess, or complete a URL from a pattern (e.g. inventing /listings/detail/<id>); if you cannot see a link to the destination, read the current page and follow the ref that leads there. " +
			"Refs come only from the most recent browser_read_page on the current page and are invalidated by any navigation or click, so read the page again after you act. If an action fails, read the page again for fresh refs and retry; only if the element is still not listed may you fall back to a valid CSS selector; if neither works, report what you observed rather than inventing a selector or URL.\n"
		if promptHasMCPBrowserTool(cfg.ToolNames) {
			// Native-primary / MCP-fallback steering, added only when an MCP browser provider (e.g. the
			// Playwright MCP) is ALSO on the surface and would otherwise shadow the native tools. The
			// native tools are the governed path (identity/credential injection, secret redaction, one
			// managed logged-in session, superseded-read purge); the MCP browser tools bypass all of that
			// and, used as the default, flood the context with per-action snapshots.
			web += "The native browser_* tools are your PRIMARY web-actuation path: they drive your one managed, already-logged-in browser session and are governed (they inject the operator's personal data and credentials at actuation without ever exposing the values, and redact secrets from page output). Treat the mcp__playwright__* browser tools as a FALLBACK: use them ONLY when a native browser tool genuinely cannot accomplish a step. Do not open a Playwright browser for work the native tools can do; it is a SEPARATE session that is not logged in and does not carry your identity/credential injection.\n"
		}
		sections = append(sections, web)
	}

	// 6a-ter. Matched instruction-skill steering. When a skill's domain genuinely
	// matches the turn, its body is injected here as model-facing guidance so the
	// model produces the answer (e.g. actually fetches), informed by the skill —
	// rather than the runtime returning the skill's canned text as the reply. This
	// is the design north-star applied to skills: steer, never replace.
	if strings.TrimSpace(cfg.SkillGuidance) != "" {
		sections = append(sections, "## Active Skill Guidance\n"+strings.TrimSpace(cfg.SkillGuidance)+"\n")
	}

	// 6a-bis. One-time onboarding nudge (runtime-owned): e.g. the agent is running
	// the small bootstrap local model and the machine can run a better one — steer
	// the model to offer the upgrade once, never replace the user's turn with it.
	if strings.TrimSpace(cfg.OnboardingGuidance) != "" {
		sections = append(sections, "## Onboarding\n"+strings.TrimSpace(cfg.OnboardingGuidance)+"\n")
	}

	// 6b. Inspection-target hint for focused filesystem inspection turns.
	if strings.TrimSpace(cfg.InspectionTarget) != "" {
		sections = append(sections, "## Inspection Target\n"+cfg.InspectionTarget+"\n")
	}
	if strings.TrimSpace(cfg.FailedSources) != "" {
		sections = append(sections, "## Previously Failed Sources\n"+cfg.FailedSources+"\n")
	}
	if strings.TrimSpace(cfg.PriorToolWork) != "" {
		sections = append(sections, "## Work Already Done In This Session\n"+cfg.PriorToolWork+"\n")
	}
	if strings.TrimSpace(cfg.DestinationTarget) != "" {
		sections = append(sections, "## Destination Target\n"+cfg.DestinationTarget+"\n")
	}
	if strings.TrimSpace(cfg.SiblingSessionActivity) != "" {
		sections = append(sections, "## Concurrent Sibling Sessions\n"+strings.TrimSpace(cfg.SiblingSessionActivity)+"\n")
	}
	if strings.TrimSpace(cfg.ToolProfile) == "focused_analysis_authoring" {
		sections = append(sections, buildAnalysisAuthoringBlock(cfg))
	}
	if strings.TrimSpace(cfg.ToolProfile) == "focused_source_code" {
		sections = append(sections, buildSourceBackedCodeBlock(cfg))
	}

	return sections
}

// buildRuntimeMetadataBlock returns enriched runtime context (Rust parity).
// Includes the per-turn local time plus operational guidance for tool use,
// workspace policy, and attribution. Lives in the dynamic tail because the local
// time changes every turn.
func buildRuntimeMetadataBlock(cfg PromptConfig) string {
	var sb strings.Builder
	hasBash := promptHasTool(cfg.ToolNames, "bash")
	sb.WriteString("## Runtime Context\n")
	if cfg.Model != "" {
		fmt.Fprintf(&sb, "- Active model: %s\n", cfg.Model)
	}
	if line := imageSupportLine(cfg.ImageSupport); line != "" {
		sb.WriteString(line)
	}
	if cfg.Workspace != "" {
		fmt.Fprintf(&sb, "- Workspace root: %s\n", cfg.Workspace)
	}
	if cfg.Version != "" {
		fmt.Fprintf(&sb, "- Agent version: %s\n", cfg.Version)
	}
	sb.WriteString("\n### Tool Operations\n")
	sb.WriteString("- File tools default to the workspace root. Use relative paths unless the user specifies an absolute allowed path (subdirectories inherit access unless denied).\n")
	if promptHasTool(cfg.ToolNames, "write_file") || promptHasTool(cfg.ToolNames, "edit_file") {
		sb.WriteString("- `write_file` and `edit_file` may target workspace-relative paths or allowed absolute paths.\n")
	}
	if hasBash {
		sb.WriteString("- `bash` runs in the workspace root (check `get_runtime_context` for effective path constraints); attribute output to the tool ('The bash command returned...'), not direct inspection.\n")
	} else {
		sb.WriteString("- When reporting tool output, attribute it to the tool that produced it instead of implying direct inspection.\n")
	}
	sb.WriteString("- Report tool errors clearly; never hide failures.\n")
	sb.WriteString("- ATTEMPT then report: call the tool rather than refusing from policy assumptions. When blocked, quote `Invoked policy:`, `Policy denied:`, or `agent.approvals.blocked_tools` verbatim, then state any remediation steps; do not blame a remote URL unless the tool returned a transport/HTTP error.\n")
	sb.WriteString("- Honor explicit output-format requests verbatim (e.g., 'only the number', single sentence) with no preface or filler.\n")
	sb.WriteString("- EXECUTE IMMEDIATELY for imperative requests (count, list, find, run, fetch): call the tool and return the result in this turn rather than acknowledging intent and stopping.\n")
	// Local time is the ONLY per-turn-varying line in this block and this block is the
	// last dynamic-tail section, so the timestamp is emitted LAST of all: llama.cpp reuses
	// the KV prefix up to the first changed token, so putting the tick at the very end lets
	// the entire session-stable prefix above it cache (recorded-state RCA: this section was
	// the sole dynamic block whose hash moved cross-turn, capping local KV reuse at ~78%).
	sb.WriteString(localTimeLine(time.Now()))
	return sb.String()
}

// localTimeLine renders the clock with the weekday named. The model does not work the weekday out
// from a date reliably (TestLocalTimeLine_NamesTheWeekday).
func localTimeLine(now time.Time) string {
	return fmt.Sprintf("\n### Current Time\n- Local time: %s, %s\n", now.Weekday(), now.Truncate(time.Minute).Format(time.RFC3339))
}

func buildAnalysisAuthoringBlock(cfg PromptConfig) string {
	var sb strings.Builder
	sb.WriteString("## Analysis + Authoring Contract\n")
	sb.WriteString("- This turn requires you to inspect a concrete filesystem target, derive facts, and then write a report artifact.\n")
	sb.WriteString("- Gather every requested field before writing. Do not fill required columns with `--`, `Unknown`, or placeholders unless a tool call has already established that the value cannot be determined.\n")
	sb.WriteString("- If the inspection target is a container directory, work across its child projects instead of collapsing the report to the current repository.\n")
	if promptHasTool(cfg.ToolNames, "inventory_projects") {
		sb.WriteString("- Prefer `inventory_projects` for project-root reports when it is available; use ad hoc shell commands only to fill metadata that the dedicated inventory tool did not provide.\n")
	}
	if promptHasTool(cfg.ToolNames, "bash") {
		sb.WriteString("- Use `bash` when filesystem or git metadata is most naturally derived from shell commands.\n")
		sb.WriteString("- For project-directory reports, prefer one structured `bash` inventory pass over repeated extension-specific globbing. Use shell commands to derive project roots, edit timestamps, and remote git direction when those fields are requested.\n")
		sb.WriteString("- For `projects in <directory>` requests, treat the immediate child directories of the inspection target as candidate project roots unless the user explicitly asks for recursive nested projects. Do not recurse every nested directory looking for repositories.\n")
	}
	sb.WriteString("- Do not commit the report until the requested metadata has been gathered or specific gaps have been proven by tool results.\n")
	sb.WriteString("- Do not ask for permission to proceed when the task and destination are already fully specified.\n")
	return sb.String()
}

func buildSourceBackedCodeBlock(_ PromptConfig) string {
	var sb strings.Builder
	sb.WriteString("## Source-Backed Code Contract\n")
	sb.WriteString("- This turn is about inspecting and modifying the current codebase, not inventing a detached greenfield design.\n")
	sb.WriteString("- Start from the resolved repository root and locate authoritative source files before proposing or applying a refactor.\n")
	sb.WriteString("- Prefer list_directory, glob_files, and read_file over broad repo inventory or speculative summaries when the current repository is already known.\n")
	sb.WriteString("- Treat bounded source discovery as progress: locating the relevant files and reading them is part of the job, not exploratory churn.\n")
	sb.WriteString("- For code audits, start with source, documentation, tests, and configuration. Do not inspect `.git`, generated artifacts, caches, tool state, or hidden integration directories first unless the user explicitly asks for history or tooling behavior.\n")
	sb.WriteString("- When the user asks for a multi-step code or architecture review, execute the requested locate/read/compare/summarize sequence in this turn when tools allow it. Do not stop after locating files and ask for confirmation to perform the remaining requested steps.\n")
	sb.WriteString("- For architecture-documentation-to-code alignment reviews, final completion requires reading the architecture documentation and at least one representative implementation artifact such as internal/pipeline/pipeline.go, an internal package file, a cmd package file, or another source file directly relevant to the documented rule.\n")
	sb.WriteString("- Do not broaden the search to parent code directories unless direct inspection of the resolved repository root has proved insufficient.\n")
	return sb.String()
}

// buildObsidianDirective conditionally injects an Obsidian preferred-destination
// block if Obsidian integration is enabled in config. Tells the agent to
// prefer writing notes/knowledge to the vault path when appropriate.
func buildObsidianDirective(cfg PromptConfig) string {
	if cfg.Obsidian == nil || !cfg.Obsidian.Enabled || cfg.Obsidian.VaultPath == "" {
		return ""
	}
	return fmt.Sprintf("## Obsidian Integration\n"+
		"An Obsidian vault is configured at: %s\n"+
		"Use the explicit `obsidian_write` tool to create or update Markdown notes. "+
		"Omit `vault_path` for the current resolved destination root or configured vault, "+
		"or provide the operator's explicit allowed vault root in `vault_path` when they named a different destination. "+
		"Do not silently redirect an explicit destination to the configured vault.\n",
		cfg.Obsidian.VaultPath)
}

// imageSupportLine tells the model whether it can see an attached image, so it can answer
// "can you see photos?" from fact and say so when an image reaches it only as a note.
func imageSupportLine(support string) string {
	switch support {
	case "direct":
		return "- Images: you can see attached images.\n"
	case "described":
		return "- Images: you cannot see images yourself. A vision model describes each attached image, and you get that description.\n"
	case "none":
		return "- Images: you cannot see images, and no vision model is configured. An attached image reaches you only as a note that it was not shown. Tell the user you cannot see it.\n"
	case "unknown":
		return "- Images: not known for this model. If the user asks, say you are not sure you can see images.\n"
	default:
		return ""
	}
}
