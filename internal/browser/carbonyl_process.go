package browser

import (
	"context"
	"os/exec"
)

func runCarbonylCommand(ctx context.Context, cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		killCarbonylCommand(cmd)
		<-done
		return ctx.Err()
	}
}
