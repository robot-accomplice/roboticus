package slackapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The Web API reports most failures as HTTP 200 with ok:false. A client that checks only the
// status would hand the agent an empty result in place of the real error.
func TestCallReportsOkFalseAsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope","needed":"search:read"}`))
	}))
	defer srv.Close()

	_, err := New("xoxb-t", srv.URL, srv.Client()).SearchMessages(context.Background(), "q", 5)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("want *APIError, got %v", err)
	}
	if apiErr.Code != "missing_scope" || apiErr.Needed != "search:read" {
		t.Fatalf("error lost Slack's code or scope: %+v", apiErr)
	}
}

// Some read methods refuse a JSON body, so every call must be form-encoded and carry the token
// as a bearer header (never as a form field, where it could reach a log of the request body).
func TestCallSendsFormBodyAndBearerToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer xoxp-t" {
			t.Errorf("Authorization = %q", got)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.PostForm.Get("token") != "" {
			t.Error("token must not be sent as a form field")
		}
		if r.URL.Path != "/conversations.history" || r.PostForm.Get("channel") != "C1" || r.PostForm.Get("limit") != "200" {
			t.Errorf("unexpected call %s %v", r.URL.Path, r.PostForm)
		}
		_, _ = w.Write([]byte(`{"ok":true,"messages":[{"ts":"1.2","user":"U1","text":"hi"}],"response_metadata":{"next_cursor":"c2"}}`))
	}))
	defer srv.Close()

	page, err := New("xoxp-t", srv.URL, srv.Client()).History(context.Background(), "C1", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Text != "hi" || page.NextCursor != "c2" {
		t.Fatalf("page = %+v", page)
	}
}
