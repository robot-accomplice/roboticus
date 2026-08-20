package agent

import (
	"fmt"

	"kopos/cmd/internal/cmdutil"
)

const agentFieldLabelWidth = 24

func printAgentField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, agentFieldLabelWidth))
}
