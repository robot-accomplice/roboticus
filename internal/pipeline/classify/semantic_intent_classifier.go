package classify

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// SemanticIntentClassifier replaces the substring-keyword intent matching with
// embedding centroids, the same machinery as GuardSemanticClassifier and
// TurnClassifier (computeCentroid, single per-prompt embed, cosine argmax with a
// runner-up margin). It classifies the USER PROMPT into an Intent.
//
// Motivation (Rule 8 conflict + 2026-06-10 manual exercise): the keyword
// classifier mapped "what MODEL of laptop should I buy?" -> model_identity
// (rewriting the answer to "Duncan reporting in, I run on X") and any "balance"/
// "wallet" substring -> financial_action. The recorded decision was that an
// embedding classifier supersedes keyword intent matching; this is that
// classifier. Accuracy matters most for the conversational intents
// (model_identity, role_play), which keep a subgoal out of executive state
// (subgoal_type.go); the remaining routing buckets are coarse by design.
//
// Two intents stay lexical because they are exact, not fuzzy, and a centroid
// would only add noise: a leading "/" is a slash command; a bare "ok"/"thanks"
// is an acknowledgement. Everything else is decided by centroid margin, falling
// back to IntentChat when no category separates cleanly.
type SemanticIntentClassifier struct {
	ec    *llm.EmbeddingClient
	cache centroidCache[map[Intent][]float32]
}

// HasEmbedder reports whether the classifier has an embedding client. Callers log it so an
// abstain can be traced to "no embedder" rather than "low margin" (Rule 13).
func (c *SemanticIntentClassifier) HasEmbedder() bool { return c != nil && c.ec != nil }

// NewSemanticIntentClassifier builds a classifier over the embedding client. A
// nil client yields a classifier whose Classify returns (IntentChat, 0) so
// callers fall back to the keyword path.
func NewSemanticIntentClassifier(ec *llm.EmbeddingClient) *SemanticIntentClassifier {
	return &SemanticIntentClassifier{ec: ec}
}

// intentExemplars: per-category prompt exemplars. The four behaviorally-gating
// categories lead; their exemplars are written to separate cleanly from the
// homographs that caused live misfires (model_identity vs "what model of X to
// buy"; financial_action vs scheduling/figurative "balance").
var intentExemplars = map[Intent][]string{
	IntentModelIdentity: {
		"who are you?",
		"what are you?",
		"what model are you running on?",
		"which model is powering you right now?",
		"what's your name?",
		"are you GPT or Claude under the hood?",
		"tell me about yourself and how you work",
		"what LLM backs you?",
		"introduce yourself",
		"what version of yourself am I talking to?",
		"is your underlying model open source or proprietary?",
	},
	IntentFinancialAction: {
		"transfer 5 ETH to this address",
		"send 100 USDC to the treasury wallet",
		"what's my wallet balance?",
		"pay the invoice from the agent wallet",
		"withdraw funds to my account",
		"deposit into the yield vault",
		"move money out of the treasury",
		"check the on-chain balance of my address",
	},
	IntentSecurityAudit: {
		"audit this smart contract for vulnerabilities",
		"review this code for security issues",
		"check for reentrancy in this Solidity",
		"run a security assessment of the auth flow",
		"find injection vulnerabilities in this handler",
		"do a threat model of this system",
		"scan the dependencies for CVEs",
		"assess the access-control on these endpoints",
	},
	IntentRolePlay: {
		"you are a dungeon master, describe the tavern",
		"pretend you are a pirate captain",
		"act as a noir detective and narrate the scene",
		"roleplay as a medieval blacksmith",
		"stay in character as the ship's AI",
		"you're the game master, what do I encounter?",
		"speak as if you were a Victorian gentleman",
		"take on the persona of a wise old wizard",
	},
	IntentScheduling: {
		"schedule a daily summary at 8am",
		"set up a cron job to run the backup nightly",
		"remind me every morning to review alerts",
		"create a recurring task for the weekly report",
		"how often do my scheduled jobs run?",
		"pause the hourly health check",
	},
	IntentFileOperation: {
		"read the config file and tell me the timeout",
		"list the files in my vault",
		"write this note to disk at notes/today.md",
		"open the readme and summarize it",
		"how many markdown files are in the docs folder?",
		"save this to a file",
	},
	IntentWebSearch: {
		"search the web for the latest on this",
		"look up the current exchange rate online",
		"find recent news about that company",
		"what's the weather right now in Geneva?",
		"check the latest release notes from the vendor",
		"google the answer to this",
	},
	IntentCodeGeneration: {
		"write a function to parse this JSON",
		"implement a binary search in Go",
		"refactor this handler to remove duplication",
		"debug why this test is failing",
		"add a method to this struct",
		"fix the off-by-one in this loop",
	},
	IntentSummarization: {
		"summarize this article",
		"give me a tldr of the discussion",
		"condense these notes into bullet points",
		"recap what we covered so far",
		"shorten this into one paragraph",
	},
	IntentTranslation: {
		"translate this into French",
		"how do you say this in Spanish?",
		"render this sentence in German",
		"put this paragraph into English",
	},
	IntentAnalysis: {
		"analyze the tradeoffs of these two approaches",
		"compare microservices versus a monolith here",
		"evaluate whether this design scales",
		"assess the risks in this plan",
		"break down why this happened",
	},
	IntentQuestion: {
		"how does TCP congestion control work?",
		"why is the sky blue?",
		"what's the difference between a list and a tuple?",
		"when did the Roman empire fall?",
		"explain how a bloom filter works",
		// Product/recommendation homographs: "what model of <device>" must land
		// here, NOT in model_identity (the agent's own identity). The embedder
		// otherwise over-weights the shared "what model" prefix (live misfire:
		// "what model of laptop should I buy" -> model_identity rewrite).
		"what model of laptop should I buy for machine learning?",
		"which model of car has the best reliability ratings?",
		"what's the best model of noise-cancelling headphones?",
		"recommend a model of mechanical keyboard for coding",
		"which brand and model of monitor should I get?",
	},
	IntentChat: {
		"how's it going?",
		"that's interesting, tell me more",
		"haha nice",
		"good morning",
		"what do you think about that?",
		"thanks for the help earlier",
	},
	// Delegation is a COMMAND to hand work to a subagent. Honoring it is user-intent
	// sovereignty; the orchestrator still self-delegates on its own judgment when the user says
	// nothing.
	//
	// Imperative exemplars alone did NOT separate commands from questions. Measured 2026-10-01 on
	// the pinned nomic embedder: 7 of 8 held-out subagent QUESTIONS classified as delegation,
	// including "what can your subagents do" (margin 0.096), because the embedding groups by
	// topic. IntentSubagentQuery below gives the same topic a question-shaped centroid, so the
	// nearest exemplar is decided by command versus question. Pinned by
	// TestSemanticDelegationVersusSubagentQuestionSoak.
	IntentDelegation: {
		"have a subagent create a report and save it to the workspace",
		"delegate this analysis to a specialist subagent",
		"spin up a subagent to handle the research and report back",
		"assign the data cleanup to one of your agents",
		"farm this task out to a specialist",
		"orchestrate subagents to complete these steps in parallel",
		"hand this off to a subagent and have them do the work",
		"get a subagent to write the summary for me",
		"use a sub-agent to gather the sources and compile them",
		"task one of your specialists with building this",
	},
	// Questions ABOUT subagents: what exists, what they can do, how delegation works. Written to
	// differ from the held-out questions in the soak test, so the test measures generalisation.
	IntentSubagentQuery: {
		"what subagents do you have",
		"describe your subagent setup",
		"inspect your current subagent configuration and report back",
		"show me what your specialist agents are capable of",
		"summarize how your sub-agents are organized",
		"check which subagents are registered in this runtime",
		"report on your delegation capabilities",
		"are subagents enabled for you?",
		"give me an overview of the agents you can hand work to",
		"what kinds of tasks can your helper agents take on?",
	},
}

// centroidSet returns the intent centroids for the client's current embedding
// version.
func (c *SemanticIntentClassifier) centroidSet(ctx context.Context) map[Intent][]float32 {
	return c.cache.get(c.ec, func() map[Intent][]float32 {
		centroids := make(map[Intent][]float32, len(intentExemplars))
		for intent, phrases := range intentExemplars {
			if centroid := computeCentroid(ctx, c.ec, phrases); centroid != nil {
				centroids[intent] = centroid
			}
		}
		return centroids
	})
}

// IntentSemanticMargin is the minimum lead the top intent centroid must have
// over the runner-up for the semantic verdict to be authoritative. Below it the
// prompt is ambiguous between categories and the classifier returns
// (IntentChat, 0) so the caller falls back to the keyword floor rather than
// acting on a coin-flip. Calibrated against the pinned nomic-embed-text embedder
// via TestSemanticIntentCalibrationSoak: held-out prompts classify to the right
// category with a top-vs-runner-up gap whose 10th percentile is ~0.03, and the
// homograph false-positives ("what model of laptop", figurative "balance")
// resolve to a non-gating category with margin to spare. Re-derive on embedder
// change (embedding_version forces this).
const IntentSemanticMargin = 0.02

// Classify embeds the prompt once and returns the best-matching Intent with a
// confidence in [0,1] (the top-vs-runner-up cosine margin, scaled). Deterministic
// lexical pre-filters handle the two exact intents (slash command,
// acknowledgement). Returns (IntentChat, 0) when the classifier/embedder is nil,
// the prompt is blank, centroids are unavailable, or no category clears the
// margin. That abstain is final: there is no keyword fallback (KOP-428).
func (c *SemanticIntentClassifier) Classify(ctx context.Context, prompt string) (Intent, float64) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return IntentChat, 0
	}
	if strings.HasPrefix(trimmed, "/") {
		return IntentCommand, 0.9
	}
	if c == nil || c.ec == nil {
		return IntentChat, 0
	}
	centroids := c.centroidSet(ctx)
	if len(centroids) == 0 {
		return IntentChat, 0
	}
	vec, err := c.ec.EmbedSingle(ctx, trimmed, llm.TaskClassification)
	if err != nil {
		log.Debug().Err(err).Msg("semantic intent classification embed failed; falling back to chat intent")
		return IntentChat, 0
	}
	var topIntent Intent
	topSim, runnerSim := -2.0, -2.0
	for intent, centroid := range centroids {
		sim := llm.CosineSimilarity(vec, centroid)
		if sim > topSim {
			runnerSim = topSim
			topSim, topIntent = sim, intent
		} else if sim > runnerSim {
			runnerSim = sim
		}
	}
	if topIntent == "" || topSim-runnerSim < IntentSemanticMargin {
		return IntentChat, 0
	}
	return topIntent, topSim
}

// ClassifyIntent is the context-free form of Classify for callers that have no
// context (classifySubgoals). It uses the background context; centroids are
// cached per embedding version.
func (c *SemanticIntentClassifier) ClassifyIntent(content string) (Intent, float64) {
	return c.Classify(context.Background(), content)
}
