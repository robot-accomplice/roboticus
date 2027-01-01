package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"roboticus/internal/httpx"
)

// MatrixConfig holds Matrix homeserver connection settings.
type MatrixConfig struct {
	HomeserverURL string   `json:"homeserver_url" mapstructure:"homeserver_url"`
	AccessToken   string   `json:"access_token" mapstructure:"access_token"`
	DeviceID      string   `json:"device_id" mapstructure:"device_id"`
	AllowedRooms  []string `json:"allowed_rooms" mapstructure:"allowed_rooms"`
	AutoJoin      bool     `json:"auto_join" mapstructure:"auto_join"`
	E2EEEnabled   bool     `json:"e2ee_enabled" mapstructure:"e2ee_enabled"`
	SyncTimeoutMs int      `json:"sync_timeout_ms" mapstructure:"sync_timeout_ms"`
}

const (
	defaultMatrixSyncTimeout = 30000 // 30s long-poll
	matrixAPIPrefix          = "/_matrix/client/v3"
)

// MatrixAdapter implements the Adapter interface for Matrix.
type MatrixAdapter struct {
	cfg       MatrixConfig
	client    httpx.HTTPDoer
	userID    string
	syncToken string
	inbound   chan InboundMessage
	Crypto    *MatrixCrypto
	// isChatAdmitted, when set, is the live admission checker (F18): a room onboarded
	// in-chat via /admit passes the gate even when it is not in the static config allowlist.
	// nil outside the daemon (tests / pure config gating), where only the config allowlist applies.
	isChatAdmitted func(scopeID string) bool
}

// NewMatrixAdapter creates a Matrix channel adapter.
func NewMatrixAdapter(cfg MatrixConfig) (*MatrixAdapter, error) {
	return NewMatrixAdapterWithHTTP(cfg, nil)
}

// NewMatrixAdapterWithHTTP creates a Matrix adapter with an injected HTTP client.
func NewMatrixAdapterWithHTTP(cfg MatrixConfig, httpClient httpx.HTTPDoer) (*MatrixAdapter, error) {
	if cfg.HomeserverURL == "" {
		return nil, fmt.Errorf("matrix: homeserver_url required")
	}
	if cfg.AccessToken == "" {
		return nil, fmt.Errorf("matrix: access_token required")
	}
	if cfg.SyncTimeoutMs <= 0 {
		cfg.SyncTimeoutMs = defaultMatrixSyncTimeout
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: time.Duration(cfg.SyncTimeoutMs+5000) * time.Millisecond,
		}
	}

	adapter := &MatrixAdapter{
		cfg:     cfg,
		client:  httpClient,
		inbound: make(chan InboundMessage, 64),
	}

	// Initialize E2EE crypto layer if enabled.
	if cfg.E2EEEnabled {
		adapter.Crypto = NewMatrixCrypto()
		log.Info().Msg("Matrix E2EE crypto initialized")
	}

	// Resolve own user ID.
	userID, err := adapter.whoami()
	if err != nil {
		return nil, fmt.Errorf("matrix: whoami failed: %w", err)
	}
	adapter.userID = userID
	log.Info().Str("user_id", userID).Msg("Matrix adapter connected")

	return adapter, nil
}

func (m *MatrixAdapter) PlatformName() string { return "matrix" }

// isRoomAllowed reports whether messages from roomID may reach the agent. It fails CLOSED on an
// empty allowlist: every other channel adapter (telegram, discord, signal, whatsapp) forces
// deny-on-empty at construction, and Matrix was the lone fail-OPEN outlier -- an operator who
// enabled Matrix without naming rooms silently exposed the agent to every joined room. Empty now
// admits nothing, which is also what the generated config reference asserts to operators (KOP-92 (#325)).
func (m *MatrixAdapter) isRoomAllowed(roomID string) bool {
	if contains(m.cfg.AllowedRooms, roomID) {
		return true
	}
	// Live in-chat admission (F18). Matrix fails CLOSED on an empty allowlist, so this check MUST
	// precede that decision or /admit could never admit anything on this channel.
	return admitted(m.isChatAdmitted, roomID)
}

func (m *MatrixAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	// Run a sync cycle to fetch new events.
	if err := m.syncOnce(ctx); err != nil {
		return nil, err
	}
	select {
	case msg := <-m.inbound:
		return &msg, nil
	default:
		return nil, nil
	}
}

func (m *MatrixAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	roomID := msg.RecipientID
	txnID := uuid.New().String()

	var body any
	eventType := "m.room.message"

	if m.Crypto != nil {
		// Encrypt the message using the Megolm session.
		encrypted, err := m.Crypto.EncryptMessage(roomID, msg.Content)
		if err != nil {
			return fmt.Errorf("matrix: encrypt message: %w", err)
		}
		body = encrypted
		eventType = "m.room.encrypted"
	} else {
		body = map[string]string{
			"msgtype": "m.text",
			"body":    msg.Content,
		}
	}

	sendURL := fmt.Sprintf("%s%s/rooms/%s/send/%s/%s",
		m.cfg.HomeserverURL, matrixAPIPrefix, roomID, eventType, txnID)

	data, _ := json.Marshal(body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, sendURL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("matrix: create send request: %w", err)
	}
	m.setAuth(req)

	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("matrix: send failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("matrix: send returned %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

func (m *MatrixAdapter) syncOnce(ctx context.Context) error {
	url := fmt.Sprintf("%s%s/sync?timeout=%d", m.cfg.HomeserverURL, matrixAPIPrefix, m.cfg.SyncTimeoutMs)
	if m.syncToken != "" {
		url += "&since=" + m.syncToken
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	m.setAuth(req)

	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("matrix: sync failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var syncResp struct {
		NextBatch   string `json:"next_batch"`
		AccountData struct {
			Events []matrixAccountDataEvent `json:"events"`
		} `json:"account_data"`
		Rooms struct {
			Join map[string]struct {
				Timeline struct {
					Events []matrixEvent `json:"events"`
				} `json:"timeline"`
			} `json:"join"`
			Invite map[string]struct{} `json:"invite"`
		} `json:"rooms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&syncResp); err != nil {
		return fmt.Errorf("matrix: decode sync: %w", err)
	}

	m.syncToken = syncResp.NextBatch
	directRooms := matrixDirectRooms(syncResp.AccountData.Events)

	// Auto-join invited rooms.
	if m.cfg.AutoJoin {
		for roomID := range syncResp.Rooms.Invite {
			_ = m.joinRoom(ctx, roomID)
		}
	}

	// Process timeline events from joined rooms.
	for roomID, room := range syncResp.Rooms.Join {
		if !m.isRoomAllowed(roomID) {
			continue
		}
		for _, event := range room.Timeline.Events {
			if event.Sender == m.userID {
				continue
			}

			var content string
			switch event.Type {
			case "m.room.message":
				content = event.Content.Body
			case "m.room.encrypted":
				if m.Crypto != nil {
					decrypted, err := m.Crypto.DecryptEvent(roomID, event.Content.Raw)
					if err != nil {
						log.Warn().Err(err).Str("room_id", roomID).Msg("Matrix: failed to decrypt event")
						continue
					}
					content = decrypted
				} else {
					log.Warn().Str("room_id", roomID).Msg("Matrix: received encrypted event but E2EE not enabled")
					continue
				}
			default:
				continue
			}

			if content == "" {
				continue
			}
			isDirect := directRooms[roomID]
			metadata := map[string]any{
				"room_id":     roomID,
				"sender_mxid": event.Sender,
				"is_direct":   isDirect,
			}
			if isDirect {
				metadata["is_group"] = false
			}

			m.inbound <- InboundMessage{
				ID:        event.EventID,
				Platform:  "matrix",
				SenderID:  event.Sender,
				ChatID:    roomID,
				Content:   content,
				Timestamp: time.Now(), // Rust parity: Utc::now() — use agent's local clock, not server TS
				Metadata:  metadata,
			}
		}
	}
	return nil
}

func (m *MatrixAdapter) joinRoom(ctx context.Context, roomID string) error {
	url := fmt.Sprintf("%s%s/rooms/%s/join", m.cfg.HomeserverURL, matrixAPIPrefix, roomID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		return err
	}
	m.setAuth(req)
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	log.Info().Str("room_id", roomID).Msg("Matrix auto-joined room")
	return nil
}

func (m *MatrixAdapter) whoami() (string, error) {
	url := m.cfg.HomeserverURL + matrixAPIPrefix + "/account/whoami"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	m.setAuth(req)
	resp, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return result.UserID, nil
}

func (m *MatrixAdapter) setAuth(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+m.cfg.AccessToken)
	req.Header.Set("Content-Type", "application/json")
}

type matrixEvent struct {
	Type           string             `json:"type"`
	EventID        string             `json:"event_id"`
	Sender         string             `json:"sender"`
	OriginServerTS int64              `json:"origin_server_ts"`
	Content        matrixEventContent `json:"content"`
}

type matrixAccountDataEvent struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

type matrixEventContent struct {
	MsgType string         `json:"msgtype"`
	Body    string         `json:"body"`
	Raw     map[string]any `json:"-"` // populated by custom unmarshal
}

// UnmarshalJSON implements custom unmarshalling to capture the raw content map
// alongside the typed fields.
func (c *matrixEventContent) UnmarshalJSON(data []byte) error {
	// First unmarshal into raw map.
	if err := json.Unmarshal(data, &c.Raw); err != nil {
		return err
	}
	// Then unmarshal typed fields.
	type plain matrixEventContent
	return json.Unmarshal(data, (*plain)(c))
}

func contains(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}

func matrixDirectRooms(events []matrixAccountDataEvent) map[string]bool {
	rooms := make(map[string]bool)
	for _, event := range events {
		if event.Type != "m.direct" {
			continue
		}
		var direct map[string][]string
		if err := json.Unmarshal(event.Content, &direct); err != nil {
			continue
		}
		for _, userRooms := range direct {
			for _, roomID := range userRooms {
				rooms[roomID] = true
			}
		}
	}
	return rooms
}

// SetChatAdmissionChecker wires the live in-chat admission gate (F18): a room an operator
// admitted with /admit is allowed even if it is not in matrix.allowed_rooms. The daemon supplies a checker
// backed by the RBAC admitted-chats table, scoped by channel name.
func (m *MatrixAdapter) SetChatAdmissionChecker(check func(scopeID string) bool) {
	m.isChatAdmitted = check
}
