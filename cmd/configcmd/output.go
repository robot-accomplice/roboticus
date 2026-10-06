package configcmd

import (
	"fmt"

	"kopos/cmd/internal/cmdutil"
)

const configFieldLabelWidth = 14

func printConfigField(label string, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("  ", label, value, configFieldLabelWidth))
}
