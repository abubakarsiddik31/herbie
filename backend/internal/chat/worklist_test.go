package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem/tool"
)

type recordedOps struct {
	added     []string
	completed []string
	removed   []string
	followups []time.Time
	notes     []string
	err       error
}

func (r *recordedOps) ops() *WorklistOps {
	return &WorklistOps{
		Add: func(_ context.Context, text string) (WorkItem, error) {
			r.added = append(r.added, text)
			return WorkItem{ID: "abcdef12-0000", Text: text}, r.err
		},
		Complete: func(_ context.Context, ref string) (WorkItem, error) {
			r.completed = append(r.completed, ref)
			return WorkItem{ID: ref, Text: "the item"}, r.err
		},
		Remove: func(_ context.Context, ref string) (WorkItem, error) {
			r.removed = append(r.removed, ref)
			return WorkItem{ID: ref, Text: "the item"}, r.err
		},
		SetFollowup: func(_ context.Context, ref string, at time.Time, note string) (WorkFollowup, error) {
			r.followups = append(r.followups, at)
			r.notes = append(r.notes, note)
			return WorkFollowup{ItemID: ref, ItemText: "the item", DueAt: at}, r.err
		},
	}
}

func run(t *testing.T, tl tool.Tool[Deps], deps Deps, args any) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := tl.Exec(context.Background(), deps, raw)
	return fmt.Sprint(res), err
}

func TestWorklistToolsRequireBot(t *testing.T) {
	rec := &recordedOps{}
	for _, tl := range []tool.Tool[Deps]{AddWorkItemTool(), CompleteWorkItemTool(), RemoveWorkItemTool(), SetFollowupTool()} {
		// Not a bot run (no BotID) or no ops wired: refused, ops untouched.
		for _, deps := range []Deps{{Worklist: rec.ops()}, {BotID: "b-1"}} {
			out, err := run(t, tl, deps, map[string]any{"text": "x", "id": "abc", "in_hours": 2})
			if err != nil || !strings.Contains(out, "only available to bots") {
				t.Fatalf("%s: out=%q err=%v", tl.Name, out, err)
			}
		}
	}
	if len(rec.added)+len(rec.completed)+len(rec.removed)+len(rec.followups) != 0 {
		t.Fatalf("ops ran for a non-bot: %+v", rec)
	}
}

func TestAddWorkItemTool(t *testing.T) {
	rec := &recordedOps{}
	deps := Deps{BotID: "b-1", Worklist: rec.ops()}
	out, err := run(t, AddWorkItemTool(), deps, map[string]any{"text": "  Send Dana the contract  "})
	if err != nil || !strings.Contains(out, "abcdef12") || len(rec.added) != 1 || rec.added[0] != "Send Dana the contract" {
		t.Fatalf("add: out=%q err=%v added=%v", out, err, rec.added)
	}
	// Bounds: empty and over-long text ask the model to retry; nothing stored.
	for _, text := range []string{"", "   ", strings.Repeat("é", MaxWorkItemChars+1)} {
		if _, err := run(t, AddWorkItemTool(), deps, map[string]any{"text": text}); err == nil {
			t.Fatalf("text of %d chars should be rejected", len(text))
		}
	}
	if len(rec.added) != 1 {
		t.Fatalf("invalid text reached the store: %v", rec.added)
	}
	// Exactly at the limit is fine.
	if _, err := run(t, AddWorkItemTool(), deps, map[string]any{"text": strings.Repeat("é", MaxWorkItemChars)}); err != nil {
		t.Fatalf("max-length text rejected: %v", err)
	}
	// A store refusal comes back as a normal result the model can read.
	rec.err = &WorklistRefusal{Reason: "your work list is full"}
	out, err = run(t, AddWorkItemTool(), deps, map[string]any{"text": "one more"})
	if err != nil || !strings.Contains(out, "your work list is full") {
		t.Fatalf("refusal: out=%q err=%v", out, err)
	}
	// Any other failure is a tool error.
	rec.err = errors.New("db down")
	if _, err := run(t, AddWorkItemTool(), deps, map[string]any{"text": "x"}); err == nil {
		t.Fatal("store failure should surface as an error")
	}
}

func TestCompleteAndRemoveWorkItemTools(t *testing.T) {
	rec := &recordedOps{}
	deps := Deps{BotID: "b-1", Worklist: rec.ops()}
	out, err := run(t, CompleteWorkItemTool(), deps, map[string]any{"id": " abcdef12 "})
	if err != nil || !strings.Contains(out, "Completed") || len(rec.completed) != 1 || rec.completed[0] != "abcdef12" {
		t.Fatalf("complete: out=%q err=%v rec=%+v", out, err, rec)
	}
	out, err = run(t, RemoveWorkItemTool(), deps, map[string]any{"id": "abcdef12"})
	if err != nil || !strings.Contains(out, "Removed") || len(rec.removed) != 1 {
		t.Fatalf("remove: out=%q err=%v rec=%+v", out, err, rec)
	}
	for _, tl := range []tool.Tool[Deps]{CompleteWorkItemTool(), RemoveWorkItemTool()} {
		if _, err := run(t, tl, deps, map[string]any{"id": "  "}); err == nil {
			t.Fatalf("%s: blank id should be rejected", tl.Name)
		}
	}
	rec.err = &WorklistRefusal{Reason: "no matching item"}
	out, err = run(t, CompleteWorkItemTool(), deps, map[string]any{"id": "zzzz"})
	if err != nil || !strings.Contains(out, "no matching item") {
		t.Fatalf("unknown id: out=%q err=%v", out, err)
	}
}

func TestSetFollowupToolBounds(t *testing.T) {
	rec := &recordedOps{}
	deps := Deps{BotID: "b-1", Worklist: rec.ops()}
	tl := SetFollowupTool()

	// in_hours within bounds.
	before := time.Now()
	out, err := run(t, tl, deps, map[string]any{"id": "abc", "in_hours": 48, "note": " check inbox "})
	if err != nil || !strings.Contains(out, "stays quiet") || len(rec.followups) != 1 {
		t.Fatalf("in_hours: out=%q err=%v", out, err)
	}
	if d := rec.followups[0].Sub(before); d < 47*time.Hour || d > 49*time.Hour {
		t.Fatalf("due in %v, want ~48h", d)
	}
	if rec.notes[0] != "check inbox" {
		t.Fatalf("note = %q", rec.notes[0])
	}
	// Absolute RFC 3339.
	at := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := run(t, tl, deps, map[string]any{"id": "abc", "at": at}); err != nil || len(rec.followups) != 2 {
		t.Fatalf("at: err=%v", err)
	}

	// Rejected: no time, past, too soon, too far, garbage, overlong note.
	bad := []map[string]any{
		{"id": "abc"},
		{"id": "abc", "at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
		{"id": "abc", "in_hours": 0.001},
		{"id": "abc", "in_hours": 24*90 + 1},
		{"id": "abc", "at": "next friday"},
		{"id": "abc", "in_hours": 2, "note": strings.Repeat("n", MaxWorkItemChars+1)},
		{"in_hours": 2},
	}
	for i, args := range bad {
		if _, err := run(t, tl, deps, args); err == nil {
			t.Fatalf("case %d %v should be rejected", i, args)
		}
	}
	if len(rec.followups) != 2 {
		t.Fatalf("invalid follow-ups reached the store: %d", len(rec.followups))
	}
	// Exactly at the horizon edge (minus slack) is accepted.
	if _, err := run(t, tl, deps, map[string]any{"id": "abc", "in_hours": 24*90 - 1}); err != nil {
		t.Fatalf("near-horizon rejected: %v", err)
	}
}

func TestWorklistBlock(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if got := WorklistBlock(now, nil, nil); got != "" {
		t.Fatalf("empty list must render nothing, got %q", got)
	}
	got := WorklistBlock(now,
		[]WorkItem{{ID: "abcdef1234567890", Text: "Send the\ncontract\nto Dana"}},
		[]WorkFollowup{{ItemID: "abcdef1234567890", ItemText: "Send the contract", DueAt: now.Add(24 * time.Hour)}})
	for _, want := range []string{"[Your open work list]", "2026-12-05T10:00:00Z", "- abcdef12 - Send the contract to Dana", "2026-12-06T10:00:00Z - item abcdef12"} {
		if !strings.Contains(got, want) {
			t.Fatalf("block missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "abcdef1234567890") {
		t.Fatalf("full ids must be shortened:\n%s", got)
	}

	// Bounded: many long items collapse to a capped list with a count.
	var items []WorkItem
	for i := 0; i < 80; i++ {
		items = append(items, WorkItem{ID: fmt.Sprintf("%08d-x", i), Text: strings.Repeat("long ", 100)})
	}
	var fups []WorkFollowup
	for i := 0; i < 30; i++ {
		fups = append(fups, WorkFollowup{ItemID: fmt.Sprintf("%08d-x", i), ItemText: "t", DueAt: now.Add(time.Hour)})
	}
	big := WorklistBlock(now, items, fups)
	if n := strings.Count(big, "\n- "); n != worklistBlockItems+worklistBlockFollowups {
		t.Fatalf("rendered %d entries, want %d", n, worklistBlockItems+worklistBlockFollowups)
	}
	if !strings.Contains(big, "(+55 more open items not shown)") || !strings.Contains(big, "(+20 more follow-ups not shown)") {
		t.Fatalf("overflow counts missing:\n%s", big)
	}
	if len(big) > 8000 {
		t.Fatalf("block is %d bytes; must stay bounded", len(big))
	}
}

func TestFollowupTask(t *testing.T) {
	task := FollowupTask("abcdef1234567890", "Send the contract", "check inbox")
	for _, want := range []string{"abcdef12", "Send the contract", "check inbox", "complete_work_item", "still outstanding"} {
		if !strings.Contains(task, want) {
			t.Fatalf("task missing %q: %s", want, task)
		}
	}
	if strings.Contains(FollowupTask("a", "b", ""), "Your note") {
		t.Fatal("empty note must not add a note clause")
	}
}
