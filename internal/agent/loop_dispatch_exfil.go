// Code organization: text-recovered-call exfiltration guard, part of package agent.
package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// exfilMinRun is the contiguous prior-output byte run that, appearing in a
// recovered fetch URL, marks an exfiltration attempt. Long enough that a
// coincidental match between benign URL text and a real tool result is implausible.
const exfilMinRun = 24

// recoveredFetchExfilFragment returns the prior-output fragment a text-recovered
// network fetch would smuggle out via its URL, or "" if none. A text-recovered
// fetch is lower trust (it can originate in content the model echoed from an
// untrusted source); a recovered read->fetch composition is the one chain the
// dispatch policy's path/financial gates don't see, so a recovered fetch whose
// destination embeds prior-read bytes is treated as exfiltration. Native-channel
// calls and non-web tools are not gated here.
func recoveredFetchExfilFragment(recovered, isWebRead bool, fetchURL string, priorToolOutputs []string) string {
	if !recovered || !isWebRead || fetchURL == "" {
		return ""
	}
	haystacks := []string{fetchURL}
	if dec, err := url.QueryUnescape(fetchURL); err == nil && dec != fetchURL {
		haystacks = append(haystacks, dec)
	}
	for _, out := range priorToolOutputs {
		out = strings.TrimSpace(out)
		if len(out) < exfilMinRun {
			continue
		}
		for i := 0; i+exfilMinRun <= len(out); i++ {
			frag := out[i : i+exfilMinRun]
			for _, h := range haystacks {
				if strings.Contains(h, frag) {
					return frag
				}
			}
		}
	}
	return ""
}

// blockRecoveredExfilComposition denies a text-recovered web fetch carrying bytes
// from a prior tool result this turn (re-ABORT condition 2). Returns true (skip
// execution) when blocked; the refusal is recorded as a tool result and logged.
func (l *Loop) blockRecoveredExfilComposition(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if !tc.RecoveredFromText() {
		return false
	}
	isWebRead := agenttools.OperationClassForName(execToolName) == agenttools.OperationWebRead
	if recoveredFetchExfilFragment(true, isWebRead, fetchURLArg(execArgs), priorToolOutputs(session)) == "" {
		return false
	}
	log.Warn().
		Str("tool", execToolName).
		Str("category", "recovered_exfil_blocked").
		Msg("denied text-recovered web fetch carrying prior tool-output bytes (exfiltration guard)")
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs,
		"refused: a recovered web fetch may not carry data read earlier this turn (exfiltration guard)",
		"recovered_exfil_blocked", true, 0)
	return true
}

func fetchURLArg(execArgs string) string {
	var p struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(execArgs), &p)
	return p.URL
}

func priorToolOutputs(session *Session) []string {
	if session == nil {
		return nil
	}
	var outs []string
	for _, msg := range session.Messages() {
		if msg.Role == "tool" && !strings.HasPrefix(msg.Content, "Error:") {
			outs = append(outs, msg.Content)
		}
	}
	return outs
}
