// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"strings"
)

func makeToolDefs(n int) []ToolDef {
	tools := make([]ToolDef, n)
	for i := range tools {
		tools[i] = ToolDef{
			Type:     "function",
			Function: ToolFuncDef{Name: "tool_" + strings.Repeat("x", i+1)},
		}
	}
	return tools
}

func makeMessages(n int, content string) []Message {
	msgs := make([]Message, n)
	for i := range msgs {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs[i] = Message{Role: role, Content: content}
	}
	return msgs
}
