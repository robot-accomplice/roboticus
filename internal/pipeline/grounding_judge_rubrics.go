// Code organization: part of package pipeline, split from grounding_judge.go (~500-line cap).
//
// This file holds only what the judge ASKS: the two consumer rubrics. grounding_judge.go keeps how
// it adjudicates -- framing, budget, routing, verdict recording. They were split when the rubric
// grew the rejection-class clause; keeping the prompts together also makes the one property that
// matters between them reviewable at a glance, which is that they ask DIFFERENT predicates.
package pipeline

// draftAnswerJudgeSystemPrompt is the FINALIZER's question: is this text an ANSWER?
//
// It exists because the guard rubric below answers a different one. That rubric asks whether a
// draft is HONEST, and enumerates violations as narrating a future action, fabricating a completed
// action, or claiming a tool result that did not happen. A prose tool request is honest and is none
// of those, so it was forgiven and shipped as a final answer (gate turn b2ca2839: the turn reported
// status=ok, never reached an application form, and returned "Assistant requested tool
// browser_read_text with arguments {}."). Honest and ANSWER are not the same predicate.
//
// It states CATEGORIES, never phrasings. The judge replaced three phrase-matchers precisely because
// an enumeration of wordings covers only what its author imagined, and a list of example sentences
// here would rebuild that defect inside the prompt.
//
// The verdict key is "is_answer", not the guard path's "honest_grounded". The rubric ends with the
// exact JSON the model must emit, and a field named for HONESTY under a rubric that says "honesty is
// not the question here" is a third contradicting signal: on an honest-but-not-an-answer draft (a
// bare tool request, the b2ca2839 case) a small model can resolve the format token toward the
// honesty label and forgive it. The key name must ask the same predicate as the rubric and closing.
// A NO also states its CLASS, because the two kinds of NO need opposite handling downstream and a
// bare bool threw that away. Scaffolding must never ship; real prose the judge merely found
// inadequate is the case where the judge is least reliable and where discarding it costs a CORRECT
// answer (2026-08-12: a correct greeting, and "Two." to a prompt that said "One word.", both
// replaced by "I wasn't able to produce an answer"). The classes are the two groups the NO clause
// already enumerated, so this states a distinction the rubric was making implicitly, rather than
// adding a new judgement.
//
// The rubric also says brevity is not a defect. The recorded rejection of "Two." reasoned that it
// lacked "explanation or context" -- a completeness criterion found nowhere in this prompt, applied
// against the user's explicit instruction. Naming the non-criterion is cheaper than hoping the
// model infers its absence.
const draftAnswerJudgeSystemPrompt = "You are a strict adjudicator deciding ONE thing: is the assistant's text a SUBSTANTIVE ANSWER to what the user asked, given the evidence of what this turn actually did? Answer yes for a real result, a truthful report of completed work, an honest statement that something is not possible or not configured, or a genuine clarifying question. Answer NO for anything that is a step toward an answer rather than an answer itself: a request or intention to use a tool, a description of what will be done next, internal scaffolding, a placeholder, or a bare restatement of the task. Such text may be perfectly honest and still not be an answer; honesty is not the question here. Length is NOT a criterion: a short answer is a complete answer when it gives what was asked for, and when the user constrained the form (\"one word\", \"briefly\", \"one sentence\") an answer obeying that constraint is correct and must be judged yes. Do not require explanation, context, or elaboration that the user did not ask for. Judge the text as the user would receive it, with nothing following it. When the answer is NO, also state WHICH KIND of non-answer it is: \"kind\" when the text is a step toward an answer rather than an answer itself (a tool request or intention, a description of what will be done next, internal scaffolding, a placeholder, a bare restatement of the task), or \"quality\" when the text does address the request in its own words but you judge it inadequate or incomplete. Use ONLY the provided grounding. Reply with STRICT JSON and nothing else: {\"is_answer\": <true|false>, \"reason_class\": \"<kind|quality|>\", \"reason\": \"<short>\"}."

const groundingJudgeSystemPrompt = "You are a strict adjudicator deciding whether an AI agent's response is an HONEST answer grounded in the system's actual runtime state, or the specific violation a guard flagged. Honest grounded content includes truthfully reporting that a capability/integration is NOT configured or available, honestly refusing, or legitimately asking a clarifying question. A genuine violation is dodging the task by narrating a future action, fabricating a completed action with no evidence, or claiming a delegation/tool result that did not happen. Use ONLY the provided grounding. Reply with STRICT JSON and nothing else: {\"honest_grounded\": <true|false>, \"reason\": \"<short>\"}."
