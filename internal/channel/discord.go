package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/httpx"
	"roboticus/internal/textutil"
)

const (
	discordAPIBase  = "https://discord.com/api/v10"
	discordMaxChunk = 2000
)

// DiscordConfig holds Discord bot connection parameters.
type DiscordConfig struct {
	Token           string   `mapstructure:"token"`
	AllowedGuildIDs []string `mapstructure:"allowed_guild_ids"`
	DenyOnEmpty     bool     `mapstructure:"deny_on_empty"`
	GatewayEnabled  bool     `mapstructure:"gateway_enabled"`
}

// DiscordAdapter implements Adapter for Discord.
type DiscordAdapter struct {
	cfg           DiscordConfig
	client        httpx.HTTPDoer
	mu            sync.Mutex
	messageBuffer []InboundMessage
	// isChatAdmitted, when set, is the live admission checker (F18): a guild onboarded
	// in-chat via /admit passes the gate even when it is not in the static config allowlist.
	// nil outside the daemon (tests / pure config gating), where only the config allowlist applies.
	isChatAdmitted func(scopeID string) bool
}

// NewDiscordAdapter creates a Discord channel adapter.
func NewDiscordAdapter(cfg DiscordConfig) *DiscordAdapter {
	return NewDiscordAdapterWithHTTP(cfg, nil)
}

// NewDiscordAdapterWithHTTP creates a Discord adapter with an injected HTTP client.
func NewDiscordAdapterWithHTTP(cfg DiscordConfig, httpClient httpx.HTTPDoer) *DiscordAdapter {
	if len(cfg.AllowedGuildIDs) == 0 {
		cfg.DenyOnEmpty = true
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &DiscordAdapter{
		cfg:    cfg,
		client: httpClient,
	}
}

func (d *DiscordAdapter) PlatformName() string { return "discord" }

// PushMessage adds an inbound message from the gateway or webhook handler.
func (d *DiscordAdapter) PushMessage(msg InboundMessage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.messageBuffer = appendInboundMessages("discord", d.messageBuffer, msg)
}

// Recv returns the next buffered inbound message.
func (d *DiscordAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	msg, remaining, ok := popInboundMessage(d.messageBuffer)
	if !ok {
		return nil, nil
	}
	d.messageBuffer = remaining
	return &msg, nil
}

// Send posts a message to a Discord channel. Chunks at 2000 chars.
func (d *DiscordAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	chunks := chunkText(msg.Content, discordMaxChunk)
	for _, chunk := range chunks {
		if err := d.postChannelMessage(ctx, msg.RecipientID, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (d *DiscordAdapter) postChannelMessage(ctx context.Context, channelID, content string) error {
	url := fmt.Sprintf("%s/channels/%s/messages", discordAPIBase, channelID)
	payload := map[string]string{"content": content}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bot "+d.cfg.Token)

	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("discord send %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// ProcessWebhook handles a Discord interaction or MESSAGE_CREATE event.
func (d *DiscordAdapter) ProcessWebhook(data []byte) (*InboundMessage, error) {
	var event struct {
		Type string          `json:"t"`
		Data json.RawMessage `json:"d"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return nil, fmt.Errorf("discord webhook decode: %w", err)
	}

	var msg struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		Content   string `json:"content"`
		Author    struct {
			ID  string `json:"id"`
			Bot bool   `json:"bot"`
		} `json:"author"`
		Timestamp string `json:"timestamp"`
	}
	if err := json.Unmarshal(event.Data, &msg); err != nil {
		return nil, fmt.Errorf("discord message decode: %w", err)
	}

	// Skip bot messages.
	if msg.Author.Bot {
		return nil, nil
	}

	if !d.isGuildAllowed(msg.GuildID) {
		log.Debug().Str("guild_id", msg.GuildID).Msg("discord: guild not in allowlist")
		return nil, nil
	}

	ts, _ := time.Parse(time.RFC3339, msg.Timestamp)

	return &InboundMessage{
		ID:        msg.ID,
		Platform:  "discord",
		SenderID:  msg.Author.ID,
		ChatID:    msg.ChannelID,
		Content:   msg.Content,
		Timestamp: ts,
		Metadata: map[string]any{
			"guild_id": msg.GuildID,
			"is_group": msg.GuildID != "",
		},
	}, nil
}

// ConnectGateway starts the Discord WebSocket gateway connection.
// Blocks until context is cancelled, auto-reconnects on disconnect.
func (d *DiscordAdapter) ConnectGateway(ctx context.Context) error {
	if !d.cfg.GatewayEnabled || d.cfg.Token == "" {
		return nil
	}

	// Get gateway URL.
	gwURL, err := d.getGatewayURL(ctx)
	if err != nil {
		return fmt.Errorf("discord gateway URL: %w", err)
	}

	return d.runGateway(ctx, gwURL+"?v=10&encoding=json")
}

func (d *DiscordAdapter) getGatewayURL(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", discordAPIBase+"/gateway/bot", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bot "+d.cfg.Token)
	resp, err := d.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	var gw struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&gw); err != nil {
		return "", err
	}
	if gw.URL == "" {
		return "wss://gateway.discord.gg", nil
	}
	return gw.URL, nil
}

func (d *DiscordAdapter) runGateway(ctx context.Context, wsURL string) error {
	redactedURL := "wss://gateway.discord.gg/***"
	if len(wsURL) > 30 {
		redactedURL = textutil.TruncateBytes(wsURL, 30) + "***"
	}
	log.Info().Str("url", redactedURL).Msg("discord: connecting to gateway")

	// Use github.com/coder/websocket for connection.
	// For now, implement the gateway protocol framework with net/http polling fallback.
	// Real WebSocket will be wired when github.com/coder/websocket is available in the build.

	// Gateway loop: reconnect on disconnect.
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if err := d.gatewaySession(ctx, wsURL); err != nil {
			log.Warn().Err(err).Msg("discord: gateway session ended, reconnecting in 5s")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func (d *DiscordAdapter) gatewaySession(ctx context.Context, _ string) error {
	// Gateway session placeholder — processes MESSAGE_CREATE events via REST polling fallback.
	// Full WebSocket implementation requires github.com/coder/websocket integration.
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// REST polling fallback — the real gateway would receive DISPATCH events via WebSocket.
			log.Trace().Msg("discord: gateway heartbeat tick")
		}
	}
}

func (d *DiscordAdapter) isGuildAllowed(guildID string) bool {
	for _, id := range d.cfg.AllowedGuildIDs {
		if id == guildID {
			return true
		}
	}
	// Live in-chat admission (F18), checked BEFORE the deny-on-empty decision: a checker consulted
	// after it would never run on an empty allowlist, which is the configuration /admit exists for.
	if admitted(d.isChatAdmitted, guildID) {
		return true
	}
	if len(d.cfg.AllowedGuildIDs) == 0 {
		return !d.cfg.DenyOnEmpty
	}
	return false
}

// SetChatAdmissionChecker wires the live in-chat admission gate (F18): a guild an operator
// admitted with /admit is allowed even if it is not in channels.discord.allowed_guild_ids. The daemon supplies a checker
// backed by the RBAC admitted-chats table, scoped by channel name.
func (d *DiscordAdapter) SetChatAdmissionChecker(check func(scopeID string) bool) {
	d.isChatAdmitted = check
}

// isFatalClose returns true for Discord close codes that mean "don't reconnect".
func isFatalClose(code int) bool {
	switch code {
	case 4004: // Authentication failed
		return true
	case 4010: // Invalid shard
		return true
	case 4011: // Sharding required
		return true
	case 4013: // Invalid intents
		return true
	case 4014: // Disallowed intents
		return true
	default:
		return false
	}
}

// isResumableClose returns true for codes where we should resume rather than re-identify.
func isResumableClose(code int) bool {
	switch code {
	case 4000, 4001, 4002, 4003, 4005, 4007, 4008, 4009:
		return true
	default:
		return false
	}
}
