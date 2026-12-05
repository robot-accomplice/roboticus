package llm

import "regexp"

// The Qwen chat-template call shape:
//
//	<tool_call>
//	<function=NAME>
//	<parameter=KEY>
//	value
//	</parameter>
//	</function>
//	</tool_call>
//
// A server that parses this shape only for the tools a request offers (Strata does) returns a call
// to any other tool as plain content. Without a matcher for it, that markup went to the user as the
// reply. The template writes a non-string value as JSON text; it is recovered as a string, the same
// as the other XML shapes.
var qwenFunctionPattern = regexp.MustCompile(`(?s)<function=([^>\s]+)>(.*?)</function>`)
var qwenParameterPattern = regexp.MustCompile(`(?s)<parameter=([^>\s]+)>(.*?)</parameter>`)
var qwenToolCallBlockPattern = regexp.MustCompile(`(?s)(?:<tool_call>\s*)?<function=[^>\s]+>.*?</function>(?:\s*</tool_call>)?`)
