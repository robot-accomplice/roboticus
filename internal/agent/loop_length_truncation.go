// Code organization: part of package agent, split from loop_think.go by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pathargs"
)

const (
	// maxLengthTruncationRetries bounds the answerless finish_reason=length recovery to a
	// SINGLE forced-conclusion continuation per turn: if the model overruns its budget
	// again after being told to answer directly, retrying only burns the serial slot.
	maxLengthTruncationRetries = 1
	// maxTruncatedToolCallRetries bounds finish_reason=length truncated tool-call recoveries
	// per turn so a model can split a large write into smaller calls without infinite looping.
	maxTruncatedToolCallRetries = 3
	// partialWriteTailRunes is the number of trailing runes quoted back to the model when
	// partial write_file content is preserved, so it can resume with append: true seamlessly.
	partialWriteTailRunes = 160
	// lengthTruncationContinuation forces a direct answer with fresh budget after an
	// answerless length overrun (typically a thinking model that spent the window reasoning).
	lengthTruncationContinuation = "Your previous response was cut off before you produced an answer because it exceeded the generation budget. Answer the user's request now, directly and concisely, with no preamble and no extended reasoning."
	// repetitionContinuation asks for one direct, concise answer after the stream repetition
	// guard stopped a runaway token loop early (#361).
	repetitionContinuation = "Your previous response was stopped early because it entered a repeating token loop. Answer the user's request directly and concisely without repeating yourself."
)

// handleLengthTruncation intercepts generations that stopped on finish_reason=length
// or finish_reason=repetition:
//  1. Repetition loops (#361): stopped early by the local stream repetition detector.
//     Record repetition_loop_detected and allow at most ONE clean retry before terminating.
//  2. Truncated tool calls (#221, #361): incomplete arguments are never blindly repaired
//     or dispatched. For write_file calls that already emitted a complete path and non-empty
//     content prefix, preserve the partial content to disk and instruct the model to resume
//     with write_file(append: true). For all other truncated calls, discard and ask for
//     smaller pieces.
//  3. Answerless overruns: empty content + no tool calls (classically a thinking model
//     that spent its whole window on reasoning_content). Record distinctly and force ONE
//     concise continuation.
//
// Returns handled=false for normal finishes or non-empty prose answers without tool calls.
func (l *Loop) handleLengthTruncation(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	if resp == nil {
		return false, ActionNoOp
	}
	if resp.FinishReason == llm.FinishReasonRepetition {
		return l.handleRepetitionStop(ctx, session, route, req, resp)
	}
	if resp.FinishReason != llm.FinishReasonLength {
		return false, ActionNoOp
	}
	if len(resp.ToolCalls) > 0 {
		return l.handleTruncatedToolCalls(ctx, session, route, req, resp)
	}
	if strings.TrimSpace(resp.Content) != "" {
		return false, ActionNoOp
	}
	l.mu.Lock()
	l.lengthRetries++
	retries := l.lengthRetries
	l.mu.Unlock()

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("length_truncation_no_answer", "warning",
			"generation hit the token budget before producing an answer",
			"The model stopped on finish_reason=length with empty content: it spent its generation budget (typically a thinking model's reasoning_content) without reaching an answer. Handled as a budget overrun, not no-progress churn.",
			map[string]any{"route": route, "retry": retries})
	}

	if retries > maxLengthTruncationRetries {
		// Forced a conclusion once and it still overran: terminate honestly instead of
		// looping. finalizeContent presents the honest no-answer fallback.
		l.terminate("loop terminated: generation truncated before an answer")
		return true, ActionFinish
	}
	l.schedulePostTruncationCompaction(session, req)
	// One bounded continuation forcing a direct, concise answer with fresh budget.
	artifact := session.BuildContinuationArtifact(lengthTruncationContinuation, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}

func (l *Loop) handleRepetitionStop(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	l.mu.Lock()
	l.lengthRetries++
	retries := l.lengthRetries
	l.mu.Unlock()

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("repetition_loop_detected", "warning",
			"generation stopped early due to repeated token loop",
			"The local stream repetition guard stopped a runaway token loop before it consumed the context window.",
			map[string]any{
				"route":         route,
				"retry":         retries,
				"output_tokens": resp.Usage.OutputTokens,
			})
	}

	if retries > maxLengthTruncationRetries {
		l.terminate("loop terminated: generation stopped due to token repetition")
		return true, ActionFinish
	}
	l.schedulePostTruncationCompaction(session, req)
	artifact := session.BuildContinuationArtifact(repetitionContinuation, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}

type savedPartialWrite struct {
	Path       string
	SavedBytes int
	Tail       string
}

// handleTruncatedToolCalls refuses to repair or dispatch arbitrary tool calls emitted
// in a finish_reason=length response (#221). For write_file calls that already emitted
// a complete path and non-empty partial content (#361), it preserves the partial content
// to disk through WriteFileTool and instructs the model to continue with append: true.
func (l *Loop) handleTruncatedToolCalls(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	l.mu.Lock()
	l.truncatedToolRetries++
	retries := l.truncatedToolRetries
	l.mu.Unlock()

	toolNames := make([]string, 0, len(resp.ToolCalls))
	var savedWrites []savedPartialWrite
	obs := llm.InferenceObserverFromContext(ctx)
	for _, tc := range resp.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			name = "unknown"
		}
		toolNames = append(toolNames, name)
		if obs != nil {
			obs.RecordEvent("tool_call_truncated_by_length", "warning",
				"tool call cut off by output length limit",
				"The response ended with finish_reason=length while emitting a tool call. The incomplete call was not repaired or dispatched.",
				map[string]any{
					"route":          route,
					"tool_name":      name,
					"argument_bytes": len(tc.Function.Arguments),
					"output_tokens":  resp.Usage.OutputTokens,
					"retry":          retries,
				})
		}
		if name == "write_file" {
			if saved, ok := l.trySavePartialWriteFile(ctx, session, tc, obs, route, resp.Usage.OutputTokens); ok {
				savedWrites = append(savedWrites, saved)
			}
		}
	}

	if retries > maxTruncatedToolCallRetries {
		l.terminate("loop terminated: tool call repeatedly truncated by output length limit")
		return true, ActionFinish
	}

	l.schedulePostTruncationCompaction(session, req)
	var msg string
	if len(savedWrites) > 0 {
		msg = formatPartialWriteContinuationMessage(savedWrites, resp.Usage.OutputTokens)
	} else {
		msg = formatTruncatedToolCallMessage(toolNames, resp.Usage.OutputTokens)
	}
	artifact := session.BuildContinuationArtifact(msg, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}

func (l *Loop) trySavePartialWriteFile(ctx context.Context, session *Session, tc llm.ToolCall, obs llm.InferenceObserver, route string, outputTokens int) (savedPartialWrite, bool) {
	if l.tools == nil {
		return savedPartialWrite{}, false
	}
	if l.tools.Get("write_file") == nil {
		return savedPartialWrite{}, false
	}
	partial, ok := extractPartialWriteFileArgs(tc.Function.Arguments)
	if !ok {
		return savedPartialWrite{}, false
	}
	tctx := l.prepareToolContext(ctx, session, tc.ID)
	if tctx == nil || strings.TrimSpace(tctx.Workspace) == "" {
		return savedPartialWrite{}, false
	}
	encoded, err := json.Marshal(struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Append  bool   `json:"append"`
	}{
		Path:    partial.Path,
		Content: partial.Content,
		Append:  partial.Append,
	})
	if err != nil {
		return savedPartialWrite{}, false
	}
	writeTool := &agenttools.WriteFileTool{}
	if _, err := writeTool.Execute(ctx, string(encoded), tctx); err != nil {
		return savedPartialWrite{}, false
	}
	if obs != nil {
		obs.RecordEvent("tool_call_truncated_partial_saved", "info",
			"saved partial write_file content after output length truncation",
			"Preserved the complete prefix of a truncated write_file call so the model can continue with append: true.",
			map[string]any{
				"route":         route,
				"path":          partial.Path,
				"saved_bytes":   len(partial.Content),
				"append":        partial.Append,
				"output_tokens": outputTokens,
			})
	}
	return savedPartialWrite{
		Path:       partial.Path,
		SavedBytes: len(partial.Content),
		Tail:       tailRunes(partial.Content, partialWriteTailRunes),
	}, true
}

func (l *Loop) schedulePostTruncationCompaction(session *Session, req *llm.Request) {
	promptEst := 0
	if req != nil && l.context != nil {
		promptEst = l.context.estimateRequestTokens(req.Messages, req.Tools)
	}
	l.mu.Lock()
	l.compactNextThink = true
	l.lastTruncatedPromptTok = promptEst
	l.mu.Unlock()
	if session != nil {
		invalidatePromptLedger(session.ID)
	}
}

func formatTruncatedToolCallMessage(toolNames []string, outputTokens int) string {
	joined := strings.Join(toolNames, ", ")
	if joined == "" {
		joined = "the tool call"
	}
	if outputTokens > 0 {
		return fmt.Sprintf(
			"Your previous output was cut off by the generation length limit after %d tokens while calling %s, so the tool call was not run. Write smaller pieces (for example, write the file in parts or use edit_file to append).",
			outputTokens, joined,
		)
	}
	return fmt.Sprintf(
		"Your previous output was cut off by the generation length limit while calling %s, so the tool call was not run. Write smaller pieces (for example, write the file in parts or use edit_file to append).",
		joined,
	)
}

func formatPartialWriteContinuationMessage(saved []savedPartialWrite, outputTokens int) string {
	var b strings.Builder
	if outputTokens > 0 {
		fmt.Fprintf(&b, "Your previous output was cut off by the generation length limit after %d tokens while calling write_file. ", outputTokens)
	} else {
		b.WriteString("Your previous output was cut off by the generation length limit while calling write_file. ")
	}
	for _, s := range saved {
		fmt.Fprintf(&b,
			"The first %d bytes were saved to %s (ending with %q). Continue writing the remaining content to %s by calling write_file with \"append\": true starting immediately after the saved tail, without repeating what was already saved. ",
			s.SavedBytes, s.Path, s.Tail, s.Path,
		)
	}
	b.WriteString("Write smaller pieces if needed.")
	return b.String()
}

type partialWriteFileArgs struct {
	Path    string
	Content string
	Append  bool
}

// extractPartialWriteFileArgs recovers a complete path and the valid decoded prefix
// of content from a truncated write_file JSON object (#361). It refuses to guess an
// incomplete path (returns false if path was not closed with a quote) and stops
// cleanly before any incomplete escape sequence or UTF-8 rune in content.
func extractPartialWriteFileArgs(raw string) (partialWriteFileArgs, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "{") {
		return partialWriteFileArgs{}, false
	}
	i := 1
	var out partialWriteFileArgs
	for i < len(s) {
		i = skipJSONSpace(s, i)
		if i >= len(s) || s[i] == '}' {
			break
		}
		if s[i] == ',' {
			i++
			continue
		}
		if s[i] != '"' {
			break
		}
		key, nextIdx, closed := scanPartialJSONString(s, i)
		if !closed {
			break
		}
		i = skipJSONSpace(s, nextIdx)
		if i >= len(s) || s[i] != ':' {
			break
		}
		i = skipJSONSpace(s, i+1)
		if i >= len(s) {
			break
		}

		switch {
		case slices.Contains(pathargs.FileAliases, key):
			if s[i] != '"' {
				return partialWriteFileArgs{}, false
			}
			val, valNext, valClosed := scanPartialJSONString(s, i)
			if !valClosed {
				return partialWriteFileArgs{}, false
			}
			if out.Path == "" {
				out.Path = strings.TrimSpace(val)
			}
			i = valNext
		case key == "content" || key == "text" || key == "markdown" || key == "new_text":
			if s[i] != '"' {
				return partialWriteFileArgs{}, false
			}
			val, valNext, _ := scanPartialJSONString(s, i)
			if out.Content == "" {
				out.Content = val
			}
			i = valNext
		case key == "append":
			if strings.HasPrefix(s[i:], "true") {
				out.Append = true
				i += len("true")
			} else if strings.HasPrefix(s[i:], "false") {
				out.Append = false
				i += len("false")
			} else {
				return partialWriteFileArgs{}, false
			}
		default:
			var ok bool
			i, ok = skipCompleteJSONValue(s, i)
			if !ok {
				return partialWriteFileArgs{}, false
			}
		}
	}
	if out.Path == "" || out.Content == "" {
		return partialWriteFileArgs{}, false
	}
	return out, true
}

func skipJSONSpace(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// scanPartialJSONString decodes a JSON string starting at s[start] == '"'.
// If the closing quote is reached, closed is true and next is the index after '"'.
// If input ends before the closing quote, closed is false and the returned string
// contains all complete runes and escape sequences decoded before truncation.
func scanPartialJSONString(s string, start int) (string, int, bool) {
	if start >= len(s) || s[start] != '"' {
		return "", start, false
	}
	var b strings.Builder
	i := start + 1
	for i < len(s) {
		ch := s[i]
		if ch == '"' {
			return b.String(), i + 1, true
		}
		if ch == '\\' {
			if i+1 >= len(s) {
				return b.String(), len(s), false
			}
			esc := s[i+1]
			switch esc {
			case '"', '\\', '/':
				b.WriteByte(esc)
				i += 2
			case 'b':
				b.WriteByte('\b')
				i += 2
			case 'f':
				b.WriteByte('\f')
				i += 2
			case 'n':
				b.WriteByte('\n')
				i += 2
			case 'r':
				b.WriteByte('\r')
				i += 2
			case 't':
				b.WriteByte('\t')
				i += 2
			case 'u':
				if i+6 > len(s) {
					return b.String(), len(s), false
				}
				code, err := strconv.ParseUint(s[i+2:i+6], 16, 16)
				if err != nil {
					return b.String(), len(s), false
				}
				b.WriteRune(rune(code))
				i += 6
			default:
				return b.String(), len(s), false
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// Incomplete multi-byte UTF-8 sequence at truncation boundary.
			return b.String(), len(s), false
		}
		b.WriteRune(r)
		i += size
	}
	return b.String(), len(s), false
}

func skipCompleteJSONValue(s string, i int) (int, bool) {
	if i >= len(s) {
		return i, false
	}
	switch s[i] {
	case '"':
		_, next, closed := scanPartialJSONString(s, i)
		return next, closed
	case '{', '[':
		openCh := s[i]
		closeCh := byte('}')
		if openCh == '[' {
			closeCh = ']'
		}
		depth := 1
		i++
		for i < len(s) && depth > 0 {
			switch s[i] {
			case '"':
				_, next, closed := scanPartialJSONString(s, i)
				if !closed {
					return len(s), false
				}
				i = next
			case openCh:
				depth++
				i++
			case closeCh:
				depth--
				i++
			default:
				i++
			}
		}
		return i, depth == 0
	default:
		start := i
		for i < len(s) && s[i] != ',' && s[i] != '}' && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			i++
		}
		return i, i > start
	}
}

func tailRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[len(runes)-maxRunes:])
}
