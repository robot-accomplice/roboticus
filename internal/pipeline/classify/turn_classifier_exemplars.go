// turn_classifier_exemplars.go — the labelled turns each classifier head is built from.
//
// These corpora are the HEADS' DEFINITIONS, not an implementation detail: a centroid means
// exactly what the turns listed under it mean, so every calibrated threshold in
// turn_classifier.go is a number measured against this text and nothing else. They live apart
// from the machinery because they change for a different reason and on a different cadence:
// a corpus changes when a head must cover a phrasing it missed in the field, while the
// machinery changes when the embedding or caching mechanism changes.
//
// Editing a corpus MOVES ITS CENTROID and therefore invalidates the threshold measured
// against it. Re-run that head's calibration soak after any change here.

package classify

// requiresToolExemplars: turns whose truthful answer/action needs a tool call —
// current/mutable/external state the model cannot know from its own weights or the
// conversation. Domain-spanning (scheduling, tasks, files, wallet, live web) so the
// centroid captures "needs a tool", not any one tool's vocabulary.
var requiresToolExemplars = []string{
	"what's the status of your scheduled jobs?",
	"are your cron jobs healthy or stalled?",
	"trigger the daily briefing job right now",
	"rerun the news monitor now",
	"when did the health check last run?",
	"list your open tasks",
	"how many markdown files are in the vault?",
	"what files are in your working directory?",
	"what is my wallet balance right now?",
	"what's the current price of ETH?",
	"what's the weather in Geneva right now?",
	"check the latest news about that company",
	"read the config file and tell me the timeout",
	"how many cron jobs are enabled?",
	// Time words about outside state: kept apart from the clock exemplars in selfContainedExemplars.
	"what time is my call with the bank on thursday?",
}

// selfContainedExemplars: turns answerable from the model's own knowledge or the
// conversation — no tool required.
var selfContainedExemplars = []string{
	"explain how TCP congestion control works",
	"write a haiku about the ocean",
	"what's the capital of France?",
	"what do you think about this approach?",
	"summarize what we just discussed",
	"what's the difference between a list and a tuple?",
	"tell me a joke",
	"rephrase that more concisely",
	"why is the sky blue?",
	"give me three ideas for a team name",
	"what are the tradeoffs of microservices?",
	"translate this sentence into French",
	// The local date and time are in every request, and so is the chat. Without these the
	// vocabulary of time read as outside state (TestTurnClockAndRecallNeedNoToolSoak).
	"what's the date?",
	"what's the time?",
	"which day is it?",
}

// topicShiftExemplars: turns that abandon the prior thread for a new subject —
// explicitly announced or implicit. A topic-shift turn starts a fresh obligation
// and must not inherit the prior turn's live-info/web-read routing. This head
// generalizes the signalsTopicChange marker list to paraphrases the magic words
// miss ("enough about that", "set that aside", "before I forget — different thing").
var topicShiftExemplars = []string{
	"let's move on to another subject: how are your cron jobs doing?",
	"enough about that, what's in my task list?",
	"set that aside for now and show me the wallet instead",
	"okay, different thing entirely: how does your memory system work?",
	"changing gears, what files are in the workspace?",
	"forget the weather, tell me about your scheduled jobs",
	"that's all I needed on that. now, about the database backups",
	"new topic: what's your update policy?",
	"putting that aside, I want to talk about security",
	"before I forget, something unrelated, is the server healthy?",
	"let's drop this and look at the budget numbers",
	"switching to something else: any open alerts?",
}

// topicContinuationExemplars: turns that stay on the prior thread — corrections,
// refinements, follow-ups, and evidence requests. These are the turns the
// fresh-external-info inheritance exists FOR (a misheard city, a follow-up about
// sources), so a false topic-shift here is the regression vector: it would drop
// the prior live-info routing exactly when it is needed.
var topicContinuationExemplars = []string{
	"no, I meant the one in Switzerland",
	"actually, it's spelled M-E-Y-R-I-N",
	"you misheard me, the city is Springfield, not Mayran",
	"what about tomorrow?",
	"and in fahrenheit?",
	"show me the sources you used for that",
	"can you double-check that number?",
	"hmm, try again with the official site",
	"that's not right, look it up again",
	"same thing but for next week",
	"include the citation links this time",
	"correction: I asked about the morning, not the evening",
}

// intentActionExemplars: imperative/command turns — the user wants something
// DONE. Phrasing-diverse and deliberately including short imperatives without
// the classifyIntent taskMarkers verbs: the proven live misroute was a short
// action turn ("rerun the daily briefing now") matching no marker and falling
// through to the <50-char conversational default (social mode, zero tools).
var intentActionExemplars = []string{
	"get the nightly report job going again",
	"rerun that briefing for me",
	"fire off the backup now",
	"post the summary to the channel",
	"queue a scan for tonight",
	"stop the indexer",
	"bump the log level to debug",
	"archive last month's reports",
	"I need the report regenerated",
	"make sure the backup actually runs tonight",
	"wipe the temp folder",
	"have the watchdog restart itself",
}

// intentQuestionExemplars: information-seeking turns — the user wants to KNOW.
// Mixes tool-backed and knowledge questions so the centroid captures the
// question speech act, not the requires-tool axis (that is head 1's job).
var intentQuestionExemplars = []string{
	"when did the last backup run?",
	"what's the difference between a VM and a container?",
	"how many jobs are scheduled?",
	"why did the deploy fail?",
	"which model are you using right now?",
	"where do you store your memories?",
	"what would happen if I disabled the cache?",
	"is the indexer still running?",
	"how does your retry logic work?",
	"who created this task?",
}

// intentSocialExemplars: phatic/social turns — greetings, thanks, banter. No
// information or action obligation.
var intentSocialExemplars = []string{
	"hey, how's it going?",
	"good morning!",
	"thanks, that's all for now",
	"haha nice one",
	"you did great today",
	"happy friday!",
	"ok cool",
	"no worries, take your time",
	"just checking in",
	"talk later",
}

// schedulingTurnExemplars: turns about the agent's OWN scheduler — job status,
// cadence, mutations. The first group has no scheduler vocabulary ("cron", "schedule ",
// "ticker"); the KOP-428 group has it. The live bug class: such turns either missed
// the scheduling profile or, when they also smelled like live info, lost the
// scheduling-vs-web tie (web-read wins by case order) and routed to web tools.
var schedulingTurnExemplars = []string{
	"is the nightly briefing still going out on time?",
	"the morning digest never arrived today",
	"push the cleanup to 3am",
	"how often does the backup actually fire?",
	"pause the hourly summary while I'm traveling",
	"did the weekly report job fire on monday?",
	"move the maintenance window to the weekend",
	"why did this morning's briefing come twice?",
	"make the digest daily instead of weekly",
	"which of your recurring jobs failed recently?",
	// KOP-428: the keyword list that caught turns naming the scheduler ("cron", "schedule ",
	// "reminder", "ticker") is gone, so the head must cover that vocabulary too.
	"what cron jobs are configured right now?",
	"set a reminder for friday at noon",
	"cancel the cron job that sends the digest",
	"delete the nightly ticker job",
	"pause the evening ticker",
}

// liveWebTurnExemplars: turns needing genuinely external/public live data —
// the web-read profile's home turf.
var liveWebTurnExemplars = []string{
	"what's the latest on the franc exchange rate?",
	"any news from the security wires this morning?",
	"look up the weather in Basel",
	"what are people saying about the new release?",
	"check the provider's status page",
	"find the current price of bitcoin",
	"what happened in the markets overnight?",
	"search for recent CVEs affecting sqlite",
	"is the airline reporting delays out of Geneva today?",
	"pull the headline inflation number for May",
}

// inspectionTurnExemplars: turns that ask the agent to look at local files —
// the workspace, the vault, a repo, a folder, a note — and report what is there.
// These route to the focused-inspection path (filesystem tools, evidence guard).
var inspectionTurnExemplars = []string{
	"list the files in my Downloads folder",
	"what's inside the docs directory?",
	"count the notes in the projects folder",
	"summarize the README in this repo",
	"what documents are on my desktop?",
	"show me what's in the vault's inbox folder",
	"which markdown files mention the budget?",
	"open the config file in the workspace and tell me the port",
	"how many PDFs are in the reports directory?",
	"read my meeting notes from last week's folder",
	"go through the TODO file and tell me what's still open",
}

// fileConceptTurnExemplars: turns that talk ABOUT files, folders or notes in
// general and need no lookup. The shared selfContained centroid has no file
// vocabulary, so without this competitor such turns lean inspection and get an
// evidence obligation no answer can discharge.
var fileConceptTurnExemplars = []string{
	"what's a good way to name project folders?",
	"is markdown better than plain text for notes?",
	"how do symbolic links work?",
	"should I keep drafts and final versions in separate directories?",
	"what does a .gitignore file do?",
	"explain the difference between relative and absolute paths",
	"how do people usually structure a personal knowledge base?",
	"what file format is best for long-term archiving?",
}

// connectorTurnExemplars: turns about account state held by a connector — mail,
// drafts, calendar, chat. They need tools too, but not the filesystem
// inspection path: forcing it there makes the agent search the workspace for
// an email (KOP-402).
var connectorTurnExemplars = []string{
	"show me the draft email in gmail",
	"what's on my calendar this afternoon?",
	"show me the unread slack messages",
	"open the draft reply and show me the text",
	"did Anna answer my email about the invoice?",
	"read me the latest message in the team channel",
	"what meetings do I have tomorrow?",
	"show me the emails I sent yesterday",
	"is there a reply in the thread with the landlord?",
	"what does the pending draft to the bank say?",
}

// communicationCommandExemplars: turns that ORDER the agent to transmit a message to a
// third party — mail, chat, a reply, a forward. The obligation these carry is a pre-call
// one: the turn is not discharged by an answer, only by a send. Phrasing-diverse and
// deliberately short in places, because the keyword list this head replaces matched on
// "send"/"email" plus a message noun and missed the imperative that names neither
// ("let Anna know I will be late").
var communicationCommandExemplars = []string{
	"send the draft to the landlord now",
	"email Anna the invoice",
	"reply to Tom and say yes",
	"forward that thread to legal",
	"let Anna know I will be late",
	"tell the team the release slipped to friday",
	"post the summary in the project channel",
	"fire off a short note to the accountant",
	"write back to the bank and accept the terms",
	"ping Marco about tomorrow's call",
	"get that message out to the whole group",
	"answer the recruiter and decline politely",
}

// communicationQuestionExemplars: turns ABOUT sending — capability questions,
// permissions, mechanics, and discussion. They must NOT take the send obligation: a
// false obligation here is a turn no answer can discharge, so the turn deadlocks. The
// lexical communicationQuestionPrefixes veto covers the common question openers; this
// centroid covers the paraphrases that open with no prefix at all.
var communicationQuestionExemplars = []string{
	"can you send email on my behalf?",
	"do you have access to my mailbox?",
	"how do you decide when to send something?",
	"what happens if a send fails halfway?",
	"is it possible for you to post to slack?",
	"I would rather review every message before it goes out",
	"remind me what your sending rules are",
	"explain the difference between a draft and a sent message",
	"which accounts can you write to?",
	"tell me about your email setup",
	"what would you write if I asked you to decline?",
	"never send anything without asking me first",
}

// delegationTaskExemplars: turns that belong on the focused-delegation surface — the
// orchestration tools must be reachable. The class is MOOD-BLIND on purpose: an order
// to delegate and a question about the roster both need the same tools present. The
// obligation to actually delegate is set by the planner (RequireDelegation), never here.
//
// Deliberately light on the words the lexical floor already matches ("subagent",
// "delegate", "orchestrate"). Those turns are decided before the head runs, so the
// centroid is built from the phrasings the floor MISSES: helpers, workers, assistants,
// fanning work out, dividing it up.
var delegationTaskExemplars = []string{
	"spin up a helper to handle the data cleanup",
	"hand this task off to one of your helpers",
	"split this work across several workers and merge the results",
	"which specialists do you have on your roster?",
	"farm the research out and collect the findings",
	"get one of your agents to draft the sections in parallel",
	"use your roster to divide this up",
	"pass this to a dedicated worker",
	"show me the status of the helpers you dispatched",
	"run these three checks at the same time with separate workers",
	"what helpers can you call on for a job this size?",
	"give each section to a different worker and collate the output",
}

// delegationAdjacentExemplars: turns that SMELL like delegation and must execute
// directly. This is the competitor that earns its place. The focused-delegation profile
// admits only delegation, capability-inventory, task-inspection and runtime-context-read
// tools, so a turn misrouted here loses web read, filesystem and authoring. The heavy
// research and authoring turns below are exactly the ones the delegation branch is
// placed ahead of in the policy switch, so they are the costliest false positives.
var delegationAdjacentExemplars = []string{
	"compile a twenty page competitive analysis report",
	"write the quarterly summary and save it to a file",
	"look through the repository and report what you find",
	"research the market and give me the numbers",
	"draft the agenda for the standup",
	"summarize the three documents in the folder",
	"check the news and write me a brief",
	"I delegated that to Priya last week, what did she say?",
	"who on the team owns this work?",
	"my manager wants this handed over to the vendor",
	"explain how task orchestration works in distributed systems",
	"do this one yourself rather than asking anyone",
}

// memoryActionTurnExemplars: turns that ask the agent to act on what it has STORED
// ABOUT THE USER — preferences, habits, past work, standing instructions — rather
// than to look at files. These route to the focused-memory-action surface, which
// turns retrieval on and pins the memory-read tools.
//
// Deliberately light on the words looksLikeMemoryBackedActionTask already matches
// ("review your memories", "proactive action"). Those turns are decided by the
// lexical floor before the head runs, so the centroid is built from the phrasings
// the floor MISSES: what you have saved, your notes on me, what you remember.
//
// The class exists because the INSPECTION head claims these turns today. Measured
// 2026-11-29: "look through what you have saved about me and act on it" scores
// InspectionMargin +0.0040, "review what you have on file for me and act on it"
// +0.0373. The inspection centroid's competitors are connector, file-concept and
// self-contained, none of which carries personal-memory vocabulary, so the
// embedding reads "what you have saved" as "a file on disk". The turn then lands
// on a focused-inspection envelope with AllowRetrieval false and a six-tool
// filesystem surface, and the agent can neither read memory nor retrieve.
var memoryActionTurnExemplars = []string{
	"use what you know about me to decide what to do next",
	"go through what you have saved about me and act on it",
	"read back over your notes on me and pick an action",
	"take the next step using what you remember about my work",
	"apply what you have stored about my preferences",
	"act on what you have learned about me so far",
	"based on everything you hold about me, do the useful thing",
	"pull up what you retained about our past work and carry it forward",
	"recall what you know about my habits and act without asking",
	"use your recollection of me to take the initiative",
	"work from what you have kept about me and move things along",
	"decide what to do from what you remember of me",
}

// artifactWriteTurnExemplars: turns that ask the agent to create, write, save,
// or update a file/note/document on disk (#356). Deliberately distinct from the
// held-out tables in #326, #334, #340, #346, #348, and #351.
var artifactWriteTurnExemplars = []string{
	"save the meeting notes to a markdown file in the workspace",
	"create a new configuration file with these database settings",
	"write a summary document and store it on disk",
	"generate a CSV export of the results and save it",
	"draft a project checklist note in the vault",
	"append today's metrics to the log file",
	"update the changelog file with the new release entry",
	"put the parsed output into a JSON file",
	"create a shell script on disk to automate the backup",
	"edit the dockerfile to pin the base image version",
}

// forbidWriteTurnExemplars: turns that explicitly forbid changing or writing
// files on disk (#356). Measured directly against artifactWriteTurn to test
// whether the bundled embedder can separate negation from positive write intent.
var forbidWriteTurnExemplars = []string{
	"inspect the code and explain it, without modifying any files",
	"do not alter, edit, or overwrite anything on disk",
	"keep all existing files untouched and only answer in chat",
	"read-only review: never change or delete workspace files",
	"avoid making any edits to the repository, just report findings",
	"you are not allowed to modify or remove any files",
	"skip writing anything to disk and print your answer here",
	"leave the source file as it is and describe what it does",
}

// inlineCodeTurnExemplars: turns asking for code, regexes, or creative text in
// chat only (no filesystem artifact) (#356). Competing centroid for
// ArtifactWriteMargin so coding-in-chat turns do not lean artifact-write.
var inlineCodeTurnExemplars = []string{
	"write a Python function that reverses a linked list and reply with the code block",
	"implement quicksort in Go and show the complete function in chat",
	"write a regular expression that matches ISO dates",
	"draft a short poem about winter mornings",
	"write a SQL query that counts active users per day",
	"provide a Go function in a fenced code block that validates an email",
}

// generalKnowledgeQuestionExemplars: conceptual, factual, or language/runtime
// questions answerable from the model's world knowledge without personal memory
// recall or external tools (KOP-24).
var generalKnowledgeQuestionExemplars = []string{
	"what is a closure in Go?",
	"explain how TCP congestion control works",
	"what is the difference between a list and a tuple in Python?",
	"define idempotency in HTTP APIs",
	"why is the sky blue?",
	"what is the capital of France?",
	"contrast symmetric and asymmetric encryption",
	"what causes a deadlock in concurrent systems?",
	"how does garbage collection work in managed runtimes?",
	"what does len of a nil slice return in Go?",
	"what is 2 + 2?",
	"summarize how a TLS handshake establishes a session key",
}

// personalRecallQuestionExemplars: questions that point at facts the user
// previously told the agent, stored notes, or earlier conversation history
// (KOP-24). Competing centroid for GeneralKnowledgeMargin so personal recall
// questions always stay on the memory retrieval path.
var personalRecallQuestionExemplars = []string{
	"what did I tell you about my project?",
	"what is the access code I gave you?",
	"do you remember my preferred editor?",
	"what did we agree on earlier?",
	"what notes have you saved for me?",
	"what was my sister's name?",
	"what did I ask you to remind me about?",
	"what did we discuss last time?",
	"where did I say I live?",
	"what deadline did I mention for the release?",
}
