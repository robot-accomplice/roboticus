package main

import (
	"fmt"
	"os"

	"roboticus/cmd"
	"roboticus/internal/security"
)

func main() {
	// Landlock re-exec shim: when this process was launched as a Landlock-confined
	// re-exec child (argv[1] == the shim sentinel), apply the inherited policy and
	// exec the real target — this never returns on success. For every normal
	// invocation it is an immediate no-op, so it must run before anything else.
	security.HandleLandlockReexec()
	// Re-exec so that the kernel's copy of the environment holds no secret, then restore the
	// full environment in Go. It runs before cobra, which reads ROBOTICUS_ variables (KOP-313).
	if err := security.HideExecEnv(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}
	cmd.Execute()
}
