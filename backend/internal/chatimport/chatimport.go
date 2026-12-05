// Package chatimport parses ChatGPT and Claude data exports into plain
// linear conversations (user/assistant text only).
package chatimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Turn struct {
	Role    string // "user" or "assistant"
	Content string
	At      time.Time
}

type Conversation struct {
	Title string
	Turns []Turn
}

var ErrUnrecognized = errors.New("unrecognized export format")

// Parse accepts the conversations.json of a ChatGPT or Claude export (an
// array, or a single conversation object) and returns the conversations
// that contain at least one text turn.
func Parse(data []byte) ([]Conversation, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		var one json.RawMessage
		if json.Unmarshal(data, &one) != nil {
			return nil, ErrUnrecognized
		}
		raw = []json.RawMessage{one}
	}
	var out []Conversation
	for _, r := range raw {
		var probe struct {
			Mapping      json.RawMessage `json:"mapping"`
			ChatMessages json.RawMessage `json:"chat_messages"`
		}
		if json.Unmarshal(r, &probe) != nil {
			return nil, ErrUnrecognized
		}
		var (
			conv Conversation
			err  error
		)
		switch {
		case len(probe.Mapping) > 0:
			conv, err = parseChatGPT(r)
		case len(probe.ChatMessages) > 0:
			conv, err = parseClaude(r)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(conv.Turns) > 0 {
			out = append(out, conv)
		}
	}
	if len(raw) > 0 && len(out) == 0 {
		return nil, ErrUnrecognized
	}
	return out, nil
}

type gptNode struct {
	Parent  string `json:"parent"`
	Message *struct {
		Author struct {
			Role string `json:"role"`
		} `json:"author"`
		CreateTime float64 `json:"create_time"`
		Content    struct {
			Type  string            `json:"content_type"`
			Parts []json.RawMessage `json:"parts"`
		} `json:"content"`
	} `json:"message"`
}

func parseChatGPT(r json.RawMessage) (Conversation, error) {
	var c struct {
		Title       string             `json:"title"`
		CurrentNode string             `json:"current_node"`
		Mapping     map[string]gptNode `json:"mapping"`
	}
	if err := json.Unmarshal(r, &c); err != nil {
		return Conversation{}, fmt.Errorf("chatgpt conversation: %w", err)
	}
	leaf := c.CurrentNode
	if leaf == "" {
		// No active leaf recorded: take the node with the latest message.
		var best float64 = -1
		ids := make([]string, 0, len(c.Mapping))
		for id := range c.Mapping {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if m := c.Mapping[id].Message; m != nil && m.CreateTime > best {
				best, leaf = m.CreateTime, id
			}
		}
	}
	var rev []Turn
	seen := map[string]bool{}
	for id := leaf; id != "" && !seen[id]; {
		seen[id] = true
		n, ok := c.Mapping[id]
		if !ok {
			break
		}
		if m := n.Message; m != nil && (m.Author.Role == "user" || m.Author.Role == "assistant") {
			var parts []string
			for _, p := range m.Content.Parts {
				var s string
				if json.Unmarshal(p, &s) == nil && strings.TrimSpace(s) != "" {
					parts = append(parts, s)
				}
			}
			if text := strings.Join(parts, "\n\n"); text != "" && (m.Content.Type == "text" || m.Content.Type == "multimodal_text") {
				rev = append(rev, Turn{Role: m.Author.Role, Content: text, At: unixTime(m.CreateTime)})
			}
		}
		id = n.Parent
	}
	turns := make([]Turn, len(rev))
	for i, t := range rev {
		turns[len(rev)-1-i] = t
	}
	return Conversation{Title: c.Title, Turns: turns}, nil
}

func parseClaude(r json.RawMessage) (Conversation, error) {
	var c struct {
		Name     string `json:"name"`
		Messages []struct {
			Sender    string    `json:"sender"`
			Text      string    `json:"text"`
			CreatedAt time.Time `json:"created_at"`
			Content   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"chat_messages"`
	}
	if err := json.Unmarshal(r, &c); err != nil {
		return Conversation{}, fmt.Errorf("claude conversation: %w", err)
	}
	conv := Conversation{Title: c.Name}
	for _, m := range c.Messages {
		role := map[string]string{"human": "user", "assistant": "assistant"}[m.Sender]
		if role == "" {
			continue
		}
		text := m.Text
		if strings.TrimSpace(text) == "" {
			var parts []string
			for _, b := range m.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, b.Text)
				}
			}
			text = strings.Join(parts, "\n\n")
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		conv.Turns = append(conv.Turns, Turn{Role: role, Content: text, At: m.CreatedAt})
	}
	return conv, nil
}

func unixTime(f float64) time.Time {
	if f <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(f), 0).UTC()
}
