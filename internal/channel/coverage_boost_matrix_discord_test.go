// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// discord.go -- isGuildAllowed edge, Send chunking, ConnectGateway empty token
// ---------------------------------------------------------------------------

func TestDiscordIsGuildAllowed_EmptyNoDeny(t *testing.T) {
	a := &DiscordAdapter{cfg: DiscordConfig{AllowedGuildIDs: []string{}, DenyOnEmpty: false}}
	if !a.isGuildAllowed("any-guild") {
		t.Fatal("should allow when empty without DenyOnEmpty")
	}
}

func TestDiscordSend_ChunkingLargeMessage(t *testing.T) {
	var requestCount int
	mock := &discordMultiMockHTTP{handler: func(r *http.Request) (int, string) {
		requestCount++
		return 200, `{"id":"1"}`
	}}

	a := NewDiscordAdapterWithHTTP(DiscordConfig{Token: "tok"}, mock)
	bigMsg := strings.Repeat("x", discordMaxChunk+100)
	err := a.Send(context.Background(), OutboundMessage{Content: bigMsg, RecipientID: "ch1"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if requestCount != 2 {
		t.Fatalf("expected 2 chunks, got %d requests", requestCount)
	}
}

type discordMultiMockHTTP struct {
	handler func(r *http.Request) (int, string)
}

func (m *discordMultiMockHTTP) Do(req *http.Request) (*http.Response, error) {
	status, body := m.handler(req)
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}, nil
}

func TestDiscordConnectGateway_EmptyToken(t *testing.T) {
	a := NewDiscordAdapter(DiscordConfig{Token: "", GatewayEnabled: true})
	err := a.ConnectGateway(context.Background())
	if err != nil {
		t.Fatalf("empty token should return nil: %v", err)
	}
}

// ---------------------------------------------------------------------------
// matrix.go -- contains helper
// ---------------------------------------------------------------------------

func TestContains_Helper(t *testing.T) {
	if !contains([]string{"a", "b", "c"}, "b") {
		t.Error("should find 'b'")
	}
	if contains([]string{"a", "b", "c"}, "d") {
		t.Error("should not find 'd'")
	}
	if contains(nil, "a") {
		t.Error("nil slice should return false")
	}
}

// ---------------------------------------------------------------------------
// Discord getGatewayURL with mock
// ---------------------------------------------------------------------------

func TestDiscord_GetGatewayURL(t *testing.T) {
	mock := &discordMultiMockHTTP{handler: func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/gateway/bot") {
			return 200, `{"url":"wss://gateway.discord.gg"}`
		}
		return 200, `{}`
	}}
	a := NewDiscordAdapterWithHTTP(DiscordConfig{Token: "tok"}, mock)
	url, err := a.getGatewayURL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if url != "wss://gateway.discord.gg" {
		t.Errorf("url = %q", url)
	}
}

func TestDiscord_GetGatewayURL_EmptyFallback(t *testing.T) {
	mock := &discordMultiMockHTTP{handler: func(r *http.Request) (int, string) {
		return 200, `{"url":""}`
	}}
	a := NewDiscordAdapterWithHTTP(DiscordConfig{Token: "tok"}, mock)
	url, err := a.getGatewayURL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if url != "wss://gateway.discord.gg" {
		t.Errorf("expected fallback URL, got %q", url)
	}
}

// ---------------------------------------------------------------------------
// matrixEventContent UnmarshalJSON
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// matrix.go -- NewMatrixAdapterWithHTTP, Send, Recv, syncOnce, joinRoom
// ---------------------------------------------------------------------------

func TestNewMatrixAdapterWithHTTP_MissingConfig(t *testing.T) {
	_, err := NewMatrixAdapterWithHTTP(MatrixConfig{}, nil)
	if err == nil {
		t.Fatal("expected error for missing homeserver_url")
	}

	_, err = NewMatrixAdapterWithHTTP(MatrixConfig{HomeserverURL: "http://hs"}, nil)
	if err == nil {
		t.Fatal("expected error for missing access_token")
	}
}

func TestNewMatrixAdapterWithHTTP_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:matrix.org"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sync") {
			_, _ = w.Write([]byte(`{"next_batch":"s1","rooms":{"join":{},"invite":{}}}`))
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "test-token",
		DeviceID:      "DEVICE1",
	}, srv.Client())
	if err != nil {
		t.Fatalf("create adapter: %v", err)
	}
	if a.PlatformName() != "matrix" {
		t.Fatalf("platform = %s", a.PlatformName())
	}
	if a.userID != "@bot:matrix.org" {
		t.Errorf("userID = %q", a.userID)
	}
}

func TestMatrixAdapter_RecvAndSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:test"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sync") {
			resp := map[string]any{
				"next_batch": "s2",
				"rooms": map[string]any{
					"join": map[string]any{
						"!room1:test": map[string]any{
							"timeline": map[string]any{
								"events": []map[string]any{
									{
										"type":             "m.room.message",
										"event_id":         "$event1",
										"sender":           "@alice:test",
										"origin_server_ts": 1700000000000,
										"content":          map[string]any{"msgtype": "m.text", "body": "hello matrix"},
									},
									// Own message should be skipped.
									{
										"type":             "m.room.message",
										"event_id":         "$event2",
										"sender":           "@bot:test",
										"origin_server_ts": 1700000001000,
										"content":          map[string]any{"msgtype": "m.text", "body": "my own msg"},
									},
								},
							},
						},
					},
					"invite": map[string]any{},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "tok",
		// Explicit: an empty allowlist now denies every room (fail closed), and this test
		// exercises sync/recv mechanics rather than the allowlist itself.
		AllowedRooms: []string{"!room1:test"},
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	msg, err := a.Recv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg == nil {
		t.Fatal("expected message")
	}
	if msg.Content != "hello matrix" {
		t.Errorf("content = %q", msg.Content)
	}
	if msg.SenderID != "@alice:test" {
		t.Errorf("sender = %q", msg.SenderID)
	}
	if got := msg.Metadata["room_id"]; got != "!room1:test" {
		t.Errorf("room_id = %v", got)
	}
	if got := msg.Metadata["sender_mxid"]; got != "@alice:test" {
		t.Errorf("sender_mxid = %v", got)
	}
}

func TestMatrixAdapter_SendPlaintext(t *testing.T) {
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:test"}`))
			return
		}
		gotMethod = r.Method
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"event_id":"$sent1"}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "tok",
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	err = a.Send(context.Background(), OutboundMessage{
		RecipientID: "!room1:test",
		Content:     "hello",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method = %s, want PUT", gotMethod)
	}
	if !strings.Contains(gotPath, "/rooms/!room1:test/send/m.room.message") {
		t.Errorf("path = %s", gotPath)
	}
}

func TestMatrixAdapter_AutoJoinInvite(t *testing.T) {
	var joinedRoomID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:test"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/join") {
			joinedRoomID = r.URL.Path
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sync") {
			resp := map[string]any{
				"next_batch": "s3",
				"rooms": map[string]any{
					"join":   map[string]any{},
					"invite": map[string]any{"!invited:test": map[string]any{}},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "tok",
		AutoJoin:      true,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	_, _ = a.Recv(context.Background()) // triggers sync which processes invite
	if !strings.Contains(joinedRoomID, "!invited:test") {
		t.Errorf("expected auto-join of !invited:test, got %q", joinedRoomID)
	}
}

func TestMatrixAdapter_AllowedRoomsFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:test"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sync") {
			resp := map[string]any{
				"next_batch": "s4",
				"rooms": map[string]any{
					"join": map[string]any{
						"!allowed:test": map[string]any{
							"timeline": map[string]any{
								"events": []map[string]any{
									{
										"type": "m.room.message", "event_id": "$e1", "sender": "@alice:test",
										"origin_server_ts": 1700000000000,
										"content":          map[string]any{"msgtype": "m.text", "body": "allowed msg"},
									},
								},
							},
						},
						"!blocked:test": map[string]any{
							"timeline": map[string]any{
								"events": []map[string]any{
									{
										"type": "m.room.message", "event_id": "$e2", "sender": "@eve:test",
										"origin_server_ts": 1700000000000,
										"content":          map[string]any{"msgtype": "m.text", "body": "blocked msg"},
									},
								},
							},
						},
					},
					"invite": map[string]any{},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "tok",
		AllowedRooms:  []string{"!allowed:test"},
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	msg, _ := a.Recv(context.Background())
	if msg == nil {
		t.Fatal("expected message from allowed room")
	}
	if msg.Content != "allowed msg" {
		t.Errorf("content = %q", msg.Content)
	}
}

// ---------------------------------------------------------------------------
// discord.go -- runGateway / gatewaySession with cancelled context
// ---------------------------------------------------------------------------

func TestDiscordGatewaySession_Cancelled(t *testing.T) {
	a := NewDiscordAdapter(DiscordConfig{Token: "tok", GatewayEnabled: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // immediately cancel

	err := a.gatewaySession(ctx, "wss://test")
	if err == nil {
		t.Fatal("expected context error")
	}
}

func TestDiscordRunGateway_Cancelled(t *testing.T) {
	a := NewDiscordAdapter(DiscordConfig{Token: "tok", GatewayEnabled: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := a.runGateway(ctx, "wss://test")
	if err == nil {
		t.Fatal("expected context error")
	}
}

func TestMatrixEventContent_UnmarshalJSON(t *testing.T) {
	data := []byte(`{"msgtype":"m.text","body":"hello","custom_field":"value"}`)
	var c matrixEventContent
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if c.MsgType != "m.text" {
		t.Errorf("MsgType = %q", c.MsgType)
	}
	if c.Body != "hello" {
		t.Errorf("Body = %q", c.Body)
	}
	if c.Raw["custom_field"] != "value" {
		t.Error("Raw should capture extra fields")
	}
}

// An EMPTY allowed_rooms list must admit NO room. Every other channel adapter
// (telegram/discord/signal/whatsapp) forces deny-on-empty at construction, so an operator who
// enables Matrix without naming rooms would otherwise silently expose the agent to every joined
// room. Fail closed, and keep the documented contract ("empty allows none") true -- the config
// reference asserts it as fact to operators (KOP-92 (#325)).
func TestMatrixAdapter_EmptyAllowedRoomsDeniesAll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/account/whoami") {
			_, _ = w.Write([]byte(`{"user_id":"@bot:test"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/sync") {
			resp := map[string]any{
				"next_batch": "s1",
				"rooms": map[string]any{
					"join": map[string]any{
						"!unlisted:test": map[string]any{
							"timeline": map[string]any{
								"events": []map[string]any{
									{
										"type": "m.room.message", "event_id": "$e9", "sender": "@eve:test",
										"origin_server_ts": 1700000000000,
										"content":          map[string]any{"msgtype": "m.text", "body": "should not be admitted"},
									},
								},
							},
						},
					},
					"invite": map[string]any{},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	a, err := NewMatrixAdapterWithHTTP(MatrixConfig{
		HomeserverURL: srv.URL,
		AccessToken:   "tok",
		// AllowedRooms deliberately empty.
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg, _ := a.Recv(ctx)
	if msg != nil {
		t.Fatalf("empty allowed_rooms must deny every room, but admitted %q from an unlisted room", msg.Content)
	}
}
