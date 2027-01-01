package agent

import (
	"fmt"

	"roboticus/cmd/internal/cmdutil"
)

const agentFieldLabelWidth = 24

func printAgentField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, agentFieldLabelWidth))
}
