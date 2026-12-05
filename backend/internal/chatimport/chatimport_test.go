package chatimport

import (
	"errors"
	"testing"
)

const chatgptFixture = `[{
  "title": "Pasta",
  "current_node": "a2",
  "mapping": {
    "root": {"parent": null, "message": null},
    "sys": {"parent": "root", "message": {"author": {"role": "system"}, "create_time": 1, "content": {"content_type": "text", "parts": ["hidden"]}}},
    "u1": {"parent": "sys", "message": {"author": {"role": "user"}, "create_time": 10, "content": {"content_type": "text", "parts": ["How to cook pasta?"]}}},
    "a1": {"parent": "u1", "message": {"author": {"role": "assistant"}, "create_time": 11, "content": {"content_type": "text", "parts": ["old branch"]}}},
    "a2": {"parent": "u1", "message": {"author": {"role": "assistant"}, "create_time": 12, "content": {"content_type": "text", "parts": ["Boil water.", {"asset": "x"}, "Add salt."]}}}
  }
}]`

const claudeFixture = `[{
  "name": "Haiku",
  "chat_messages": [
    {"sender": "human", "text": "Write a haiku", "created_at": "2026-01-02T03:04:05Z"},
    {"sender": "assistant", "text": "", "created_at": "2026-01-02T03:04:09Z", "content": [{"type": "text", "text": "Quiet pond at dusk"}, {"type": "tool_use", "text": "x"}]},
    {"sender": "tool", "text": "ignored"}
  ]
}]`

func TestParseChatGPTFollowsCurrentBranch(t *testing.T) {
	got, err := Parse([]byte(chatgptFixture))
	if err != nil || len(got) != 1 {
		t.Fatalf("parse: %v %v", got, err)
	}
	c := got[0]
	if c.Title != "Pasta" || len(c.Turns) != 2 {
		t.Fatalf("conversation: %+v", c)
	}
	if c.Turns[0].Role != "user" || c.Turns[0].Content != "How to cook pasta?" {
		t.Fatalf("first turn: %+v", c.Turns[0])
	}
	if c.Turns[1].Content != "Boil water.\n\nAdd salt." || c.Turns[0].At.IsZero() {
		t.Fatalf("second turn: %+v", c.Turns[1])
	}
}

func TestParseClaude(t *testing.T) {
	got, err := Parse([]byte(claudeFixture))
	if err != nil || len(got) != 1 {
		t.Fatalf("parse: %v %v", got, err)
	}
	c := got[0]
	if c.Title != "Haiku" || len(c.Turns) != 2 {
		t.Fatalf("conversation: %+v", c)
	}
	if c.Turns[1].Role != "assistant" || c.Turns[1].Content != "Quiet pond at dusk" {
		t.Fatalf("assistant turn: %+v", c.Turns[1])
	}
}

func TestParseRejectsUnknown(t *testing.T) {
	for _, in := range []string{`not json`, `[{"foo": 1}]`, `"x"`} {
		if _, err := Parse([]byte(in)); !errors.Is(err, ErrUnrecognized) {
			t.Fatalf("%q: %v", in, err)
		}
	}
	if got, err := Parse([]byte(`[]`)); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}
