package tools

// DescribesAgentItself reports whether a tool's output describes the AGENT'S OWN MACHINERY rather
// than the world the user asked about.
//
// It exists for one narrow but load-bearing purpose: deciding what may be shown to a user as an
// answer when the model produced none. Such output is legitimate and necessary AS INPUT TO THE
// MODEL -- "Not in the catalog: playwright_mcp. Check the tool catalog for exact names." is how the
// loop tells the model to pick a different tool, and a memory recall is how it grounds itself. It
// is never an answer to a user's question, because it is not about their question.
//
// Measured 2026-08-02, baseline-primary soak, web_capability_truth: a turn asked to open
// example.com returned, as its user-visible reply, that catalog instruction concatenated with three
// recalled cron-job memories. The turn had made 58 tool calls over 30 attempts and ended degraded
// with no answer, and the finalize fallback joined its last tool results into prose. Both filters
// then in place passed the text -- it is readable, and it is not a serialized payload -- because
// they ask whether output LOOKS like prose, and this output does. The missing question was whose
// voice it is in.
//
// Keyed on the operation class rather than on phrases in the text, so a new introspective tool is
// covered by classifying it (which it needs anyway) instead of by anyone remembering to add its
// wording to a list of strings to suppress.
//
// Memory reads are deliberately NOT included, though the same soak turn leaked those too. Their
// output is an envelope wrapped around genuine content: "recall_memory found 3 stored value(s)" is
// the subsystem narrating itself, but the values under it can be exactly what was asked for -- a
// deadline-bail turn recalling "Your mentor is Dr. Priya Venkataraman" must still answer with it.
// Suppressing the whole tool would trade a leak for a silence. The envelope is stripped instead,
// by StripMemoryRecallEnvelope, which lives next to the code that writes it.
func DescribesAgentItself(toolName string) bool {
	if OperationClassForName(toolName) == OperationCapabilityInventory {
		return true
	}
	// get_memory_stats is classed OperationMemoryRead beside recall_memory, but the two differ in
	// exactly the way that matters here: recall_memory returns remembered CONTENT, while this
	// returns counts about the memory subsystem. "memory: 3 entries, 0 pending" answers no
	// question a user asked.
	//
	// Named here rather than reclassified. Four subsystems key on OperationMemoryRead -- the
	// weak-model floor guard, behavioural deferral evidence, tool selection and policy priority --
	// and moving this tool between classes would silently change all of them to fix a finalize
	// bug. The class is right for what it is used for; this predicate simply needs a finer cut.
	return toolName == "get_memory_stats"
}
