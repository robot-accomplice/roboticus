package media

import (
	"fmt"

	"roboticus/cmd/internal/cmdutil"
)

const mediaFieldLabelWidth = 11

func printMediaField(label, value string) {
	fmt.Println(cmdutil.CLITheme().CLIFieldLine("", label, value, mediaFieldLabelWidth))
}
