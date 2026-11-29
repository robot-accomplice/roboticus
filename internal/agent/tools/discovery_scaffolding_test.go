package tools

// Code organization: test file split by responsibility (~500-line cap).

import "testing"

// A tool CATALOGUE is never an answer, however readable it is.
//
// THE DEFECT THIS PINS, from a real turn. Asked to review a week of email, the agent called
// get_tool_list three times across four react turns, never called read_inbox despite its appearing
// in the second and third listings, and the answer-synthesis fallback handed the user the catalogue:
//
//	Available tools (73). Load the ones you need with request_tools:
//	- echo: Echo the input message back as output. Useful for testing.
//
// The filter guarding that path asks whether output is READABLE, and a catalogue is perfectly
// readable prose, so it passed. Readability cannot answer the question that matters, which is
// whether the text is an answer. That is a property of WHICH TOOL produced it.
//
// Matching on identity rather than content is the point: a name check cannot be defeated by a
// catalogue that happens to read well, and it cannot accidentally suppress a genuine result that
// happens to mention tools, which a content match would.
func TestToolIsDiscoveryScaffolding(t *testing.T) {
	for _, name := range []string{"get_tool_list", "request_tools", SearchCapabilitiesName, "GET_TOOL_LIST", "  request_tools  "} {
		if !ToolIsDiscoveryScaffolding(name) {
			t.Errorf("%q is a discovery tool; its output describes what the agent COULD do and must "+
				"never be synthesised into an answer", name)
		}
	}
	// Tools that produce evidence about the user's request must NOT be filtered: suppressing them
	// would strip the material an answer is supposed to be built from.
	for _, name := range []string{"read_inbox", "read_file", "query_table", "bash", "recall_memory", ""} {
		if ToolIsDiscoveryScaffolding(name) {
			t.Errorf("%q produces evidence, not scaffolding; filtering it would discard the material "+
				"the answer is built from", name)
		}
	}
}
