package media

import "github.com/spf13/cobra"

// Commands returns all media proof commands for registration on the root command.
func Commands() []*cobra.Command {
	return []*cobra.Command{voiceCmd, cameraCmd, videoCmd}
}
