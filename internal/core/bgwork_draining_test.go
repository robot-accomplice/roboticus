package core

import (
	"context"
	"testing"
	"time"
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

	// Occupy the worker so Drain is genuinely waiting when we submit.
	released := make(chan struct{})
	w.Submit("holder", func(context.Context) { <-released })

	drained := make(chan struct{})
	go func() {
		w.Drain(2 * time.Second)
		close(drained)
	}()

	// Give Drain time to set the gate and enter wg.Wait.
	deadline := time.After(time.Second)
	for !w.draining.Load() {
		select {
		case <-deadline:
			t.Fatal("Drain did not set the draining gate; Submit would race wg.Wait")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	// This is the call that used to panic the process.
	submitted := false
	w.Submit("racer", func(context.Context) { submitted = true })

	close(released)
	select {
	case <-drained:
	case <-time.After(3 * time.Second):
		t.Fatal("Drain did not return")
	}
	if submitted {
		t.Fatal("a task submitted during drain ran; ingress must be closed before wg.Wait")
	}
}
