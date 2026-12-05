package connectors

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	SlackProvider = "slack"
	SlackBaseURL  = "https://slack.com/api"
	// slackSignatureSkew is how far a request timestamp may drift before the
	// signature is refused as a replay.
	slackSignatureSkew = 5 * time.Minute
	// SlackMaxMessageRunes keeps replies under Slack's text limit.
	SlackMaxMessageRunes = 3500
)

// SlackClient talks to the Slack Web API with a bot token.
type SlackClient struct {
	BaseURL string
	HTTP    *http.Client
	Token   string
}

// SlackChannel is a public channel the bot can see.
type SlackChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsMember bool   `json:"isMember"`
}

func (c *SlackClient) base() string {
	if c.BaseURL == "" {
		return SlackBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

type slackReply struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error"`
	Channels []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		IsMember bool   `json:"is_member"`
	} `json:"channels"`
}

func (c *SlackClient) call(ctx context.Context, method string, payload any) (slackReply, error) {
	if strings.TrimSpace(c.Token) == "" {
		return slackReply{}, ErrNotConnected
	}
	b, _ := json.Marshal(payload)
	body, err := doJSON(ctx, c.HTTP, http.MethodPost, c.base()+"/"+method, c.Token, bytes.NewReader(b), "application/json; charset=utf-8", nil)
	if err != nil {
		return slackReply{}, err
	}
	var r slackReply
	if err := json.Unmarshal(body, &r); err != nil {
		return slackReply{}, fmt.Errorf("decode slack response: %w", err)
	}
	if !r.OK {
		switch r.Error {
		case "invalid_auth", "token_revoked", "token_expired", "account_inactive", "not_authed":
			return slackReply{}, ErrAuthExpired
		}
		return slackReply{}, fmt.Errorf("slack error: %s", r.Error)
	}
	return r, nil
}

// PostMessage sends text to a channel, optionally inside a thread.
func (c *SlackClient) PostMessage(ctx context.Context, channel, text, threadTS string) error {
	payload := map[string]any{"channel": channel, "text": Truncate(text, SlackMaxMessageRunes)}
	if threadTS != "" {
		payload["thread_ts"] = threadTS
	}
	_, err := c.call(ctx, "chat.postMessage", payload)
	return err
}

// ListChannels lists public channels.
func (c *SlackClient) ListChannels(ctx context.Context, limit int) ([]SlackChannel, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if strings.TrimSpace(c.Token) == "" {
		return nil, ErrNotConnected
	}
	v := url.Values{"limit": {strconv.Itoa(limit)}, "types": {"public_channel"}, "exclude_archived": {"true"}}
	body, err := doJSON(ctx, c.HTTP, http.MethodGet, c.base()+"/conversations.list?"+v.Encode(), c.Token, nil, "", nil)
	if err != nil {
		return nil, err
	}
	var r slackReply
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode slack response: %w", err)
	}
	if !r.OK {
		if r.Error == "invalid_auth" || r.Error == "token_revoked" || r.Error == "not_authed" {
			return nil, ErrAuthExpired
		}
		return nil, fmt.Errorf("slack error: %s", r.Error)
	}
	out := make([]SlackChannel, 0, len(r.Channels))
	for _, ch := range r.Channels {
		out = append(out, SlackChannel{ID: ch.ID, Name: ch.Name, IsMember: ch.IsMember})
	}
	return out, nil
}

// VerifySlackSignature checks Slack's v0 request signature over the raw body.
func VerifySlackSignature(secret, timestamp, signature string, body []byte, now time.Time) bool {
	if secret == "" || timestamp == "" || signature == "" {
		return false
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(ts, 0))
	if age < 0 {
		age = -age
	}
	if age > slackSignatureSkew {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + timestamp + ":"))
	mac.Write(body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(signature))
}

// SlackEnvelope is the outer Events API payload.
type SlackEnvelope struct {
	Type      string     `json:"type"`
	Challenge string     `json:"challenge"`
	TeamID    string     `json:"team_id"`
	EventID   string     `json:"event_id"`
	Event     SlackEvent `json:"event"`
}

// SlackEvent is the inner message / app_mention event.
type SlackEvent struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	User        string `json:"user"`
	BotID       string `json:"bot_id"`
	Text        string `json:"text"`
	Channel     string `json:"channel"`
	ChannelType string `json:"channel_type"`
	TS          string `json:"ts"`
	ThreadTS    string `json:"thread_ts"`
}

// ParseSlackEnvelope decodes an Events API body.
func ParseSlackEnvelope(body []byte) (SlackEnvelope, error) {
	var e SlackEnvelope
	if err := json.Unmarshal(body, &e); err != nil {
		return SlackEnvelope{}, errors.New("invalid slack payload")
	}
	return e, nil
}

// CleanMention strips the leading bot mention from a message.
func CleanMention(text, botUserID string) string {
	if botUserID != "" {
		text = strings.ReplaceAll(text, "<@"+botUserID+">", "")
	}
	return strings.TrimSpace(text)
}
