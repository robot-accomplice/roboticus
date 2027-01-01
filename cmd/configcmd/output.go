package configcmd

import (
	"fmt"

	"roboticus/cmd/internal/cmdutil"
)

const configFieldLabelWidth = 14

func printConfigField(label string, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("  ", label, value, configFieldLabelWidth))
}
