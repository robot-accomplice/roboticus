package slackapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Escape must leave no live control sequence, and a second pass must not change the text: the
// delivery queue can retry a text that was already escaped.
func TestEscape_NeutralizesAndIsIdempotent(t *testing.T) {
	in := "<!channel> ping <@U1> & <https://evil|bank> &amp; ok"
	once := Escape(in)
	want := "&lt;!channel&gt; ping &lt;@U1&gt; &amp; &lt;https://evil|bank&gt; &amp; ok"
	if once != want {
		t.Fatalf("Escape = %q, want %q", once, want)
	}
	if twice := Escape(once); twice != once {
		t.Fatalf("second Escape changed the text: %q", twice)
	}
}

func recordForm(t *testing.T, reply string) (*httptest.Server, *url.Values) {
	t.Helper()
	got := &url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		*got = r.PostForm
		got.Set("_path", r.URL.Path)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

// A post must reach the thread it names, and it must not make Slack fetch URLs from the text
// (an unfurl is an outbound request the text controls).
func TestPostMessage_ThreadAndNoUnfurl(t *testing.T) {
	srv, got := recordForm(t, `{"ok":true,"channel":"C1","ts":"9.9"}`)
	p, err := New("xoxb-t", srv.URL, srv.Client()).PostMessage(context.Background(), "C1", "hi", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if p != (Posted{Channel: "C1", TS: "9.9"}) {
		t.Fatalf("Posted = %+v", p)
	}
	for k, v := range map[string]string{"_path": "/chat.postMessage", "thread_ts": "1.0", "unfurl_links": "false", "unfurl_media": "false"} {
		if got.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, got.Get(k), v)
		}
	}
}

func TestPostMessage_NoThreadTSWhenEmpty(t *testing.T) {
	srv, got := recordForm(t, `{"ok":true,"channel":"C1","ts":"9.9"}`)
	if _, err := New("xoxb-t", srv.URL, srv.Client()).PostMessage(context.Background(), "C1", "hi", ""); err != nil {
		t.Fatal(err)
	}
	if got.Has("thread_ts") {
		t.Fatal("thread_ts sent for a top-level post")
	}
}

func TestOpenDM_ReturnsConversationID(t *testing.T) {
	srv, got := recordForm(t, `{"ok":true,"channel":{"id":"D7"}}`)
	id, err := New("xoxb-t", srv.URL, srv.Client()).OpenDM(context.Background(), []string{"U1", "U2"})
	if err != nil || id != "D7" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if got.Get("users") != "U1,U2" {
		t.Fatalf("users = %q", got.Get("users"))
	}
}
