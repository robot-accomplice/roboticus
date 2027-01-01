package updatecmd

import (
	"fmt"

	"roboticus/cmd/internal/cmdutil"
)

const updateFieldLabelWidth = 16

func printUpdateField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, updateFieldLabelWidth))
}
