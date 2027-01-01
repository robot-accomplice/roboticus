// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import (
	"roboticus/internal/pipeline/retrypolicy"
	"strings"
)

// outputContractNote restates, for the model, the output contracts OutputContractGuard enforces on
// this reply, or returns "" when the prompt sets none. It reads the guard's own parsers, so the
// prompt and the guard cannot disagree about what the reply must be.
//
// WHY A NOTE AFTER THE INSTRUCTION. The bundled 3B follows an output contract when something after
// the instruction restates it. The memory block used to do that by accident (its Plan repeats the
// user's request) until b967f366 moved it in front of the user turn. web_chat_stream_liveness then
// failed 3 of 3 at 15750958 ("okay" for "ok", paraphrases). Replay of the exact recorded request:
// 3/10 as recorded, 10/10 with this note last. On the recorded continuity_topic_anchor_ready
// request the note changed nothing (READY 8/8 either way), so b967f366's fix holds.
//
// Bullet counts are left out on purpose: the guard accepts a prose answer to "give me 3 reasons",
// and a note demanding bullets would change answers the guard already accepts.
func outputContractNote(prompt string) string {
	var lines []string
	if literal := retrypolicy.ReplyOnlyLiteralCased(prompt); literal != "" {
		lines = append(lines, "- Reply with exactly this and nothing else: "+literal)
	}
	if phrase := includedPhraseContract(prompt); phrase != "" {
		lines = append(lines, "- Include this exact phrase, word for word: "+phrase)
	}
	if countOnlyContractRequested(prompt) && !isFutureScopedOutputContract(prompt) {
		lines = append(lines, "- Reply with the number only: digits and nothing else.")
	}
	if oneSentenceContractRe.MatchString(prompt) {
		lines = append(lines, "- One sentence.")
	}
	if len(lines) == 0 {
		return ""
	}
	return "[Output contract for this reply]\n" + strings.Join(lines, "\n")
}
