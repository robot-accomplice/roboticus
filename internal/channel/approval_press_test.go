package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pressTestID = "0123456789abcdef0123456789abcdef:call_0123456789abcdef0123456789abcdef"

// Telegram refuses callback data over 64 bytes, and an approval id does not fit. The button must
// carry a value that fits and still names exactly the request it was drawn for.
func TestApprovalPressData_FitsTelegramAndNamesItsRequest(t *testing.T) {
	for _, d := range []ApprovalDecision{ApprovalDecisionApprove, ApprovalDecisionDeny} {
		data := approvalPressData(d, pressTestID)
		assert.LessOrEqual(t, len(data), 64, "callback data %q is over Telegram's 64 bytes", data)
		got, token, ok := parseApprovalPressData(data)
		require.True(t, ok)
		assert.Equal(t, d, got)
		assert.Equal(t, ApprovalPressToken(pressTestID), token)
	}
	assert.NotEqual(t, ApprovalPressToken(pressTestID), ApprovalPressToken(pressTestID+"x"))
}

// A button some other app put in the chat is not a decision.
func TestParseApprovalPressData_RefusesValuesThisEngineDidNotWrite(t *testing.T) {
	for _, v := range []string{"", "approve", "other-app:approve:" + ApprovalPressToken("x"),
		approvalActionApprove + ":short", approvalPressPrefix + ":delete:" + ApprovalPressToken("x")} {
		_, _, ok := parseApprovalPressData(v)
		assert.False(t, ok, "value %q was read as a decision", v)
	}
}

// The question carries Approve and Reject on Slack, and an ordinary message carries none.
func TestSlackSend_ApprovalQuestionCarriesButtons(t *testing.T) {
	f := newFakeSlack(t, func(int32) []string { return nil })
	a := f.adapter(SlackConfig{})

	require.NoError(t, a.Send(context.Background(), OutboundMessage{RecipientID: "D1", Content: "hello"}))
	require.NoError(t, a.Send(context.Background(), OutboundMessage{
		RecipientID: "D1", Content: "Before I run send_email", ApprovalButtonsFor: pressTestID}))

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.posts, 2)
	assert.Nil(t, f.posts[0]["blocks"], "an ordinary message grew buttons")
	var blocks []struct {
		Type     string `json:"type"`
		Elements []struct {
			ActionID string `json:"action_id"`
			Value    string `json:"value"`
		} `json:"elements"`
	}
	require.NoError(t, json.Unmarshal([]byte(f.posts[1]["blocks"].(string)), &blocks))
	require.Len(t, blocks, 2)
	require.Equal(t, "actions", blocks[1].Type)
	require.Len(t, blocks[1].Elements, 2)
	for i, want := range []ApprovalDecision{ApprovalDecisionApprove, ApprovalDecisionDeny} {
		got, token, ok := parseApprovalPressData(blocks[1].Elements[i].Value)
		require.True(t, ok)
		assert.Equal(t, want, got)
		assert.Equal(t, ApprovalPressToken(pressTestID), token)
	}
}

func slackPressPayload(user, channelID, actionID, value string) json.RawMessage {
	p, _ := json.Marshal(map[string]any{
		"type":    "block_actions",
		"user":    map[string]string{"id": user},
		"channel": map[string]string{"id": channelID},
		"message": map[string]string{"text": "Before I run send_email", "ts": "1700.1"},
		"actions": []map[string]string{{"action_id": actionID, "value": value, "action_ts": "1700.2"}},
	})
	return p
}

// THE PRESSER IS THE PAYLOAD'S user.id. The adapter hands it on with the request's token and
// decides nothing. A press from a user the adapter does not admit never reaches the daemon.
func TestSlackInteractive_ApprovalPressCarriesThePresserFromSlack(t *testing.T) {
	a := NewSlackAdapter(SlackConfig{AllowedUserIDs: []string{"UOP"}}, nil)
	value := approvalPressData(ApprovalDecisionApprove, pressTestID)

	assert.Equal(t, slackDropNotAllowed, a.handleInteractive(slackPressPayload("USTRANGER", "D1", approvalActionApprove, value)))
	assert.Equal(t, slackDropNotMessage, a.handleInteractive(slackPressPayload("UOP", "D1", "some_other_action", value)))
	assert.Equal(t, slackAccepted, a.handleInteractive(slackPressPayload("UOP", "D1", approvalActionApprove, value)))

	msg, err := a.Recv(context.Background())
	require.NoError(t, err)
	require.NotNil(t, msg)
	require.NotNil(t, msg.ApprovalPress)
	assert.Equal(t, "UOP", msg.SenderID)
	assert.Equal(t, "D1", msg.ChatID)
	assert.Equal(t, ApprovalDecisionApprove, msg.ApprovalPress.Decision)
	assert.Equal(t, ApprovalPressToken(pressTestID), msg.ApprovalPress.Token)
	assert.Equal(t, "1700.1", msg.ApprovalPress.MessageRef)
	assert.Empty(t, msg.Content, "a press must not read as a message to the model")
	next, _ := a.Recv(context.Background())
	assert.Nil(t, next, "a refused or foreign press was buffered")
}

// apiRecorder records Web API and Bot API calls by path, with their bodies.
type apiRecorder struct {
	mu    sync.Mutex
	calls map[string]string
}

func newAPIRecorder(t *testing.T) (*apiRecorder, *httptest.Server) {
	t.Helper()
	rec := &apiRecorder{calls: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		rec.mu.Lock()
		rec.calls[r.URL.Path] = r.PostForm.Encode()
		rec.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return rec, srv
}

// A decided request loses its buttons on Slack, so nobody presses a stale one. A refusal goes to the
// presser alone and leaves the operator's buttons in place.
func TestSlackAnswerApprovalPress_FinalReplacesTheButtonsRefusalIsEphemeral(t *testing.T) {
	rec, srv := newAPIRecorder(t)
	a := NewSlackAdapter(SlackConfig{APIBase: srv.URL}, nil)
	p := ApprovalPress{MessageRef: "1700.1", OriginalText: "Before I run send_email"}

	require.NoError(t, a.AnswerApprovalPress(context.Background(), "D1", "USTRANGER", p, "Only an operator can decide this request.", false))
	require.NoError(t, a.AnswerApprovalPress(context.Background(), "D1", "UOP", p, "Approved. Running send_email now.", true))

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Contains(t, rec.calls["/chat.postEphemeral"], "user=USTRANGER")
	update := rec.calls["/chat.update"]
	require.NotEmpty(t, update, "the decided question kept its buttons")
	assert.Contains(t, update, "ts=1700.1")
	assert.NotContains(t, update, "actions", "the update still carries buttons")
}

// The question carries Approve and Reject on Telegram, on the last chunk only.
func TestTelegramSend_ApprovalQuestionCarriesButtons(t *testing.T) {
	mock := &telegramMockHTTP{}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "t"}, mock)
	require.NoError(t, a.Send(context.Background(), OutboundMessage{
		RecipientID: "777", Content: "Before I run send_email", ApprovalButtonsFor: pressTestID}))

	var sent []string
	for i, path := range mock.paths {
		if strings.HasSuffix(path, "/sendMessage") {
			sent = append(sent, mock.bodies[i])
		}
	}
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0], approvalPressData(ApprovalDecisionApprove, pressTestID))
	assert.Contains(t, sent[0], approvalPressData(ApprovalDecisionDeny, pressTestID))
}

func telegramCallbackUpdate(fromID int64, data string) string {
	u, _ := json.Marshal(map[string]any{
		"update_id": 9,
		"callback_query": map[string]any{
			"id": "cb-1", "data": data, "from": map[string]any{"id": fromID},
			"message": map[string]any{"message_id": 55, "text": "Before I run send_email",
				"chat": map[string]any{"id": 777, "type": "private"}},
		},
	})
	return string(u)
}

// Both Telegram ingress paths read a press the same way, with the presser from from.id. A press on
// a button this engine did not write is not a decision, and the chat admission gate still applies.
func TestTelegram_CallbackQueryBecomesAnApprovalPressOnBothIngressPaths(t *testing.T) {
	data := approvalPressData(ApprovalDecisionDeny, pressTestID)
	mock := &telegramMockHTTP{responses: []mockResponse{{200, `{"ok":true,"result":[` + telegramCallbackUpdate(777, data) + `]}`}}}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "t", AllowedChatIDs: []int64{777}}, mock)

	polled, err := a.Recv(context.Background())
	require.NoError(t, err)
	hooked, err := a.ProcessWebhookBatch([]byte(telegramCallbackUpdate(777, data)))
	require.NoError(t, err)
	require.Len(t, hooked, 1)
	assert.Contains(t, mock.bodies[0], "callback_query", "getUpdates does not ask for button presses")

	for _, msg := range []*InboundMessage{polled, &hooked[0]} {
		require.NotNil(t, msg)
		require.NotNil(t, msg.ApprovalPress)
		assert.Equal(t, "777", msg.SenderID)
		assert.Equal(t, "777", msg.ChatID)
		assert.Equal(t, ApprovalDecisionDeny, msg.ApprovalPress.Decision)
		assert.Equal(t, ApprovalPressToken(pressTestID), msg.ApprovalPress.Token)
		assert.Equal(t, "cb-1", msg.ApprovalPress.CallbackID)
		assert.Equal(t, "55", msg.ApprovalPress.MessageRef)
	}

	foreign, err := a.ProcessWebhookBatch([]byte(telegramCallbackUpdate(777, "some-other-bot:ok")))
	require.NoError(t, err)
	assert.Empty(t, foreign)

	// A chat the adapter does not admit cannot press its way in.
	closed := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "t"}, &telegramMockHTTP{})
	denied, err := closed.ProcessWebhookBatch([]byte(telegramCallbackUpdate(777, data)))
	require.NoError(t, err)
	assert.Empty(t, denied, "a press from a chat that is not admitted reached the daemon")
}

// Telegram needs every callback answered, or the button spins. A decided request also loses its
// buttons.
func TestTelegramAnswerApprovalPress_AnswersAndClearsTheButtons(t *testing.T) {
	mock := &telegramMockHTTP{}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "t"}, mock)
	p := ApprovalPress{CallbackID: "cb-1", MessageRef: "55", OriginalText: "Before I run send_email"}

	require.NoError(t, a.AnswerApprovalPress(context.Background(), "777", "777", p, "Approved. Running send_email now.", true))

	require.Len(t, mock.paths, 2)
	assert.True(t, strings.HasSuffix(mock.paths[0], "/answerCallbackQuery"))
	assert.True(t, strings.HasSuffix(mock.paths[1], "/editMessageText"))
	assert.Contains(t, mock.bodies[1], `"inline_keyboard":[]`)
}
