package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem/model"
)

// fakeBotNotes is an in-memory BotMemoryOps keyed by bot, resolving ids the
// way the real adapter does (only the calling bot's notes are candidates).
type fakeBotNotes struct {
	notes map[string][]BotNote
	next  int
	evict []string
}

func newFakeBotNotes() *fakeBotNotes { return &fakeBotNotes{notes: map[string][]BotNote{}} }

func (f *fakeBotNotes) Remember(_ context.Context, botID, fact, replaces string) (BotRememberResult, error) {
	if len(fact) > 40 {
		return BotRememberResult{}, &BotMemoryRejected{Reason: "too long"}
	}
	if replaces != "" {
		n, err := ResolveBotNote(f.notes[botID], replaces)
		if err != nil {
			return BotRememberResult{}, err
		}
		for i := range f.notes[botID] {
			if f.notes[botID][i].ID == n.ID {
				f.notes[botID][i].Content = fact
				return BotRememberResult{Note: f.notes[botID][i], Replaced: true, UsedBytes: 10, CapBytes: 100}, nil
			}
		}
	}
	f.next++
	n := BotNote{ID: fmt.Sprintf("%08d-aaaa", f.next), Content: fact}
	f.notes[botID] = append(f.notes[botID], n)
	return BotRememberResult{Note: n, Evicted: f.evict, UsedBytes: 90, CapBytes: 100}, nil
}

func (f *fakeBotNotes) Forget(_ context.Context, botID, ref string) (BotNote, error) {
	n, err := ResolveBotNote(f.notes[botID], ref)
	if err != nil {
		return BotNote{}, err
	}
	kept := f.notes[botID][:0]
	for _, x := range f.notes[botID] {
		if x.ID != n.ID {
			kept = append(kept, x)
		}
	}
	f.notes[botID] = kept
	return n, nil
}

func runRemember(t *testing.T, deps Deps, args string) (string, error) {
	t.Helper()
	out, err := RememberTool().Exec(context.Background(), deps, json.RawMessage(args))
	return out.Text, err
}

func TestRememberToolBotScoped(t *testing.T) {
	ops := newFakeBotNotes()
	var shared []string
	deps := Deps{BotID: "bot-a", BotMemory: ops, SaveMemory: func(_ context.Context, f string) error {
		shared = append(shared, f)
		return nil
	}}

	out, err := runRemember(t, deps, `{"fact":"likes tea"}`)
	if err != nil || !strings.Contains(out, "Saved to your memory [00000001]: likes tea") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if len(shared) != 0 {
		t.Fatalf("a bot run must never write the shared memory: %v", shared)
	}

	out, err = runRemember(t, deps, `{"fact":"likes green tea","replaces":"[00000001]"}`)
	if err != nil || !strings.Contains(out, "Updated your memory [00000001]: likes green tea") {
		t.Fatalf("replace out=%q err=%v", out, err)
	}
	if len(ops.notes["bot-a"]) != 1 {
		t.Fatalf("replace must not duplicate: %+v", ops.notes["bot-a"])
	}

	ops.evict = []string{"old one"}
	out, _ = runRemember(t, deps, `{"fact":"second fact"}`)
	if !strings.Contains(out, "1 oldest note(s) were dropped: old one") {
		t.Fatalf("eviction not reported: %q", out)
	}
}

func TestRememberToolBotRejectionIsRetryable(t *testing.T) {
	deps := Deps{BotID: "bot-a", BotMemory: newFakeBotNotes()}
	_, err := runRemember(t, deps, `{"fact":"`+strings.Repeat("x", 80)+`"}`)
	var retry *model.ModelRetry
	if !errors.As(err, &retry) {
		t.Fatalf("expected ModelRetry, got %v", err)
	}
}

func TestBotMemoryScopeBoundaries(t *testing.T) {
	ops := newFakeBotNotes()
	a := Deps{BotID: "bot-a", BotMemory: ops}
	b := Deps{BotID: "bot-b", BotMemory: ops}
	if _, err := runRemember(t, a, `{"fact":"a-secret"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := runRemember(t, b, `{"fact":"b-secret"}`); err != nil {
		t.Fatal(err)
	}
	aID := ShortNoteID(ops.notes["bot-a"][0].ID)

	// Bot B cannot replace or forget bot A's note by its id.
	var retry *model.ModelRetry
	if _, err := runRemember(t, b, `{"fact":"hijack","replaces":"`+aID+`"}`); !errors.As(err, &retry) {
		t.Fatalf("cross-bot replace must be rejected, got %v", err)
	}
	_, err := ForgetTool().Exec(context.Background(), b, json.RawMessage(`{"id":"`+aID+`"}`))
	if !errors.As(err, &retry) {
		t.Fatalf("cross-bot forget must be rejected, got %v", err)
	}
	if got := ops.notes["bot-a"]; len(got) != 1 || got[0].Content != "a-secret" {
		t.Fatalf("bot A's notes were touched: %+v", got)
	}

	// The model cannot name another bot: scope comes from Deps only.
	if _, err := runRemember(t, a, `{"fact":"mine","botId":"bot-b","bot_id":"bot-b"}`); err != nil {
		t.Fatal(err)
	}
	if len(ops.notes["bot-b"]) != 1 {
		t.Fatalf("bot B gained notes it never wrote: %+v", ops.notes["bot-b"])
	}

	// Forget works on the bot's own note.
	out, err := ForgetTool().Exec(context.Background(), a, json.RawMessage(`{"id":"`+aID+`"}`))
	if err != nil || !strings.Contains(out.Text, "Forgot: a-secret") {
		t.Fatalf("forget: %q %v", out.Text, err)
	}
}

func TestForgetToolUnavailableAndBadArgs(t *testing.T) {
	out, err := ForgetTool().Exec(context.Background(), Deps{}, json.RawMessage(`{"id":"abc"}`))
	if err != nil || !strings.Contains(out.Text, "not available") {
		t.Fatalf("out=%q err=%v", out.Text, err)
	}
	var retry *model.ModelRetry
	_, err = ForgetTool().Exec(context.Background(), Deps{BotID: "x", BotMemory: newFakeBotNotes()}, json.RawMessage(`{}`))
	if !errors.As(err, &retry) {
		t.Fatalf("missing id must be retryable: %v", err)
	}
}

func TestResolveBotNote(t *testing.T) {
	notes := []BotNote{{ID: "aaaaaaaa-1111"}, {ID: "aaaaaaab-2222"}}
	if n, err := ResolveBotNote(notes, "[AAAAAAAB]"); err != nil || n.ID != "aaaaaaab-2222" {
		t.Fatalf("n=%+v err=%v", n, err)
	}
	if _, err := ResolveBotNote(notes, "aaaaaaa"); err == nil {
		t.Fatal("ambiguous prefix must fail")
	}
	if _, err := ResolveBotNote(notes, ""); err == nil {
		t.Fatal("empty ref must fail")
	}
	if _, err := ResolveBotNote(notes, "zzzz"); err == nil {
		t.Fatal("unknown ref must fail")
	}
}
