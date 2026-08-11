// Code organization: part of package pipeline. The autonomous turn's honest-failure terminal.
package pipeline

import (
	"fmt"
	"strings"

	"roboticus/internal/llm"
)

// An autonomous turn has nobody to ask and nobody to read a stack trace. When it cannot do what it
// was scheduled to do, the useful outcome is a truthful account of that, delivered once — not a
// guard-exhaustion error thrown at the scheduler after the loop has churned through its retries.
//
// GuardContext.Autonomous was added for exactly this, and its own doc comment names two prior
// incidents it was meant to prevent ("production wasted 11 retries on an agency memory-diagnose;
// revived cron briefings exhausted the guard"). Nothing ever read the field, so neither was
// prevented. Recorded again on the 2026-08-11 cloud battery: the "quiet ticker" cron was asked to
// record a tick with request_tools, recall_memory and get_tool_list on its surface and nothing that
// could record anything. It answered "Tick recorded." four times; the answer judge correctly
// refused each as a claim of work with no evidence behind it; the loop churned, terminated, and
// returned empty content, which surfaced as
// "guard retries exhausted: standard inference rejected empty assistant content".
//
// Every actor in that chain behaved correctly except the last one. The judge was right that the
// draft was unsupported. The loop was right to stop. The only defect is that a turn which has
// honestly failed had no way to SAY so, so it said nothing, and saying nothing is what the guard
// rejected.

// autonomousDenialMaxAttempted bounds how many attempted steps the denial enumerates. A scheduled
// task that thrashed can accumulate a long trail, and a failure report nobody reads to the end is
// no better than the empty string it replaces.
const autonomousDenialMaxAttempted = 5

// honestAutonomousDenial composes the terminal answer for an autonomous turn that finished with
// nothing to say. It is assembled ONLY from what recorded state actually shows — which tools ran,
// and whether they succeeded — because a failure report that guesses is worse than the exhaustion
// error it replaces: that error was at least unambiguously a failure, whereas an invented
// explanation reads as diagnosis.
//
// Returns "" when the session is nil, so the caller keeps its existing failure path rather than
// substituting an empty "honest" answer.
func honestAutonomousDenial(session *Session) string {
	if session == nil {
		return ""
	}

	attempted, succeeded, failed := autonomousToolTrail(session.Messages())

	var b strings.Builder
	b.WriteString("This scheduled task did not complete.")

	switch {
	case len(attempted) == 0:
		// The shape that produced this fix: no tool ran at all, so there is no execution to
		// report. Naming that plainly is the whole value — it distinguishes "the work failed"
		// from "the work was never attempted", and only the second points at the tool surface.
		b.WriteString(" No tool was run, so no part of it was actually carried out.")
	case failed == 0:
		fmt.Fprintf(&b, " %d tool call(s) ran and returned, but the run did not reach a usable result.", succeeded)
	default:
		fmt.Fprintf(&b, " Of %d tool call(s), %d failed.", len(attempted), failed)
	}

	if len(attempted) > 0 {
		b.WriteString("\n\nSteps attempted:")
		for i, step := range attempted {
			if i >= autonomousDenialMaxAttempted {
				fmt.Fprintf(&b, "\n- ...and %d more", len(attempted)-autonomousDenialMaxAttempted)
				break
			}
			b.WriteString("\n- " + step)
		}
	}

	b.WriteString("\n\nNothing was recorded or delivered as a result of this run. " +
		"Treat this as a failed run, not a completed one.")
	return b.String()
}

// autonomousToolTrail reads the turn's tool messages into a human-readable trail plus the
// success/failure counts. It reads ToolFailed, the executor's own verdict, rather than re-deriving
// an outcome from the output text.
func autonomousToolTrail(msgs []llm.Message) (attempted []string, succeeded, failed int) {
	names := map[string]string{}
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			names[tc.ID] = tc.Function.Name
		}
	}
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = names[m.ToolCallID]
		}
		if name == "" {
			name = "tool"
		}
		if m.ToolFailed {
			failed++
			attempted = append(attempted, name+" — failed")
			continue
		}
		succeeded++
		attempted = append(attempted, name+" — ran")
	}
	return attempted, succeeded, failed
}
