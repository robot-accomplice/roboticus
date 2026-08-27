package core

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Drain cancels the context AFTER waiting, deliberately, so in-flight tasks are not
// aborted. That means throughout the whole drain window the context is still live, and
// Submit's orDone check passes -- so without a separate gate Submit proceeds to wg.Add
// while wg.Wait is running, which the runtime panics on:
// "WaitGroup is reused before previous Wait has returned".
//
// The panic is thrown inside a bare goroutine, so it is unrecoverable and kills the process
// mid-Stop, skipping MCP.CloseAll, Browser.Stop, store.Close and RemovePIDFile.
//
// This asserts the gate holds: a Submit racing an in-progress Drain is DROPPED, not added.
func TestSubmitDuringDrainIsDroppedRatherThanPanicking(t *testing.T) {
	w := NewBackgroundWorker(2)

	// Occupy the worker so Drain is genuinely waiting when we submit. The holder signals
	// that it is RUNNING, so the test never guesses at timing to get that far.
	running := make(chan struct{})
	released := make(chan struct{})
	w.Submit("holder", func(context.Context) {
		close(running)
		<-released
	})
	<-running

	drained := make(chan struct{})
	go func() {
		w.Drain(2 * time.Second)
		close(drained)
	}()

	// Poll the observable condition rather than sleeping a fixed interval: the point is
	// that Drain has entered its wait, and only the flag says so.
	assert.Eventually(t, func() bool { return w.draining.Load() }, 2*time.Second, time.Millisecond,
		"Drain did not set the draining gate before waiting; Submit would race wg.Wait")

	// This is the call that used to panic the process.
	ran := make(chan struct{})
	w.Submit("racer", func(context.Context) { close(ran) })

	close(released)
	select {
	case <-drained:
	case <-time.After(3 * time.Second):
		t.Fatal("Drain did not return")
	}
	select {
	case <-ran:
		t.Fatal("a task submitted during drain ran; ingress must be closed before wg.Wait")
	default:
	}
}
