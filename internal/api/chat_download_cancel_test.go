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
	if r.cur.Status != "failed" || r.cur.Err != "canceled" {
		t.Fatalf("canceled download must be marked failed/canceled, got status=%q err=%q", r.cur.Status, r.cur.Err)
	}

	if r.cancelActive() {
		t.Fatal("cancelActive after the download already ended must be a no-op")
	}
}
