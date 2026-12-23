package api

import "testing"

// Explicit cancellation must abort a RUNNING download (invoking its cancel func) and mark it
// failed/canceled so the UI surfaces the stop rather than a silent disappearance, and must be a
// no-op when nothing is running or the download already finished.
func TestChatDownloadRegistry_CancelActive(t *testing.T) {
	r := &chatDownloadRegistry{}

	if r.cancelActive() {
		t.Fatal("cancelActive on an idle registry must return false (nothing to cancel)")
	}

	r.start("repo/x", "model.gguf")
	canceled := false
	r.setCancel(func() { canceled = true })

	if !r.cancelActive() {
		t.Fatal("cancelActive on a running download must return true")
	}
	if !canceled {
		t.Fatal("cancelActive must invoke the download's cancel func")
	}
	if r.cur.Status != "cancelled" || r.cur.Err != "" {
		t.Fatalf("cancelled download must be marked status=cancelled err=\"\", got status=%q err=%q", r.cur.Status, r.cur.Err)
	}
	// A trailing context.Canceled error from the aborted HTTP request must not overwrite "cancelled" with "failed".
	r.fail("context canceled")
	if r.cur.Status != "cancelled" {
		t.Fatalf("fail() after cancelActive() must preserve cancelled state, got status=%q", r.cur.Status)
	}

	if r.cancelActive() {
		t.Fatal("cancelActive after the download already ended must be a no-op")
	}
}
