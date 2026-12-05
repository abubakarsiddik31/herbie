package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

// Tool names for a bot's open work list and follow-ups.
const (
	AddWorkItemToolName      = "add_work_item"
	CompleteWorkItemToolName = "complete_work_item"
	RemoveWorkItemToolName   = "remove_work_item"
	SetFollowupToolName      = "set_followup"
)

// Bounds on the work list. The block injected into a run's system prompt is
// bounded separately (worklistBlock* below), so a full list never floods it.
const (
	MaxWorkItemChars    = 300
	MaxOpenWorkItems    = 50
	MaxPendingFollowups = 20
	// MaxFollowupHorizon is how far ahead a follow-up may be set.
	MaxFollowupHorizon = 90 * 24 * time.Hour
	// MinFollowupLead keeps a follow-up from firing inside the run that set it.
	MinFollowupLead = time.Minute

	worklistBlockItems     = 25
	worklistBlockFollowups = 10
	worklistBlockItemChars = 200
	worklistShortIDLen     = 8
)

// WorkItem is one entry on a bot's work list as the tools see it.
type WorkItem struct {
	ID   string
	Text string
}

// WorkFollowup is a pending follow-up as the tools and prompt see it.
type WorkFollowup struct {
	ID       string
	ItemID   string
	ItemText string
	Note     string
	DueAt    time.Time
}

// WorklistOps backs the work-list tools for one bot run. Refs are the short
// ids the prompt shows (or full ids); implementations resolve them and return
// *WorklistRefusal for user-facing refusals (unknown id, full list).
type WorklistOps struct {
	Add         func(ctx context.Context, text string) (WorkItem, error)
	Complete    func(ctx context.Context, ref string) (WorkItem, error)
	Remove      func(ctx context.Context, ref string) (WorkItem, error)
	SetFollowup func(ctx context.Context, ref string, at time.Time, note string) (WorkFollowup, error)
}

// WorklistRefusal is a reason the model's request was declined; tools relay it
// as a normal result so the model can adjust.
type WorklistRefusal struct{ Reason string }

func (e *WorklistRefusal) Error() string { return e.Reason }

// ShortWorkID is the id form shown to the model.
func ShortWorkID(id string) string {
	if len(id) > worklistShortIDLen {
		return id[:worklistShortIDLen]
	}
	return id
}

// ValidateWorkText applies the shared item-text rule and returns the trimmed text.
func ValidateWorkText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > MaxWorkItemChars {
		return "", fmt.Errorf("item text must be 1-%d characters", MaxWorkItemChars)
	}
	return text, nil
}

// oneLine collapses whitespace and clips to n runes so an item cannot break
// the prompt block's one-line-per-entry shape.
func oneLine(s string, n int) string {
	return clipRunes(strings.Join(strings.Fields(s), " "), n)
}

// WorklistBlock renders the bot's outstanding work for its system prompt:
// open items (oldest first, bounded) and pending follow-ups. Empty when the
// bot has neither, so an idle bot's prompt is unchanged.
func WorklistBlock(now time.Time, items []WorkItem, followups []WorkFollowup) string {
	if len(items) == 0 && len(followups) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Your open work list]\n")
	fmt.Fprintf(&b, "Current time (UTC): %s\n", now.UTC().Format(time.RFC3339))
	if len(items) > 0 {
		b.WriteString("Things you still owe the user (id - item). Complete or remove each one as you finish it:\n")
		for i, it := range items {
			if i == worklistBlockItems {
				fmt.Fprintf(&b, "(+%d more open items not shown)\n", len(items)-i)
				break
			}
			fmt.Fprintf(&b, "- %s - %s\n", ShortWorkID(it.ID), oneLine(it.Text, worklistBlockItemChars))
		}
	}
	if len(followups) > 0 {
		b.WriteString("Follow-ups you scheduled (you will be prompted then):\n")
		for i, f := range followups {
			if i == worklistBlockFollowups {
				fmt.Fprintf(&b, "(+%d more follow-ups not shown)\n", len(followups)-i)
				break
			}
			fmt.Fprintf(&b, "- %s - item %s: %s\n", f.DueAt.UTC().Format(time.RFC3339), ShortWorkID(f.ItemID), oneLine(f.ItemText, worklistBlockItemChars))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// FollowupTask is the task text a due follow-up queues as a background run.
// The item is known to still be open; the bot re-checks and speaks only if it
// is genuinely still outstanding.
func FollowupTask(itemID, itemText, note string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Follow-up: earlier you left this open on your work list (item %s): %q.", ShortWorkID(itemID), oneLine(itemText, 300))
	if n := strings.TrimSpace(note); n != "" {
		fmt.Fprintf(&b, " Your note: %q.", oneLine(n, 300))
	}
	b.WriteString(" Re-check whether it is still outstanding using this conversation and your tools." +
		" If you can finish it now, do so and call complete_work_item." +
		" If it is still outstanding, post one short message to the user saying where it stands." +
		" If it turns out to be done already, call complete_work_item and say nothing more.")
	return b.String()
}

func worklistGate(deps Deps) (*WorklistOps, bool) {
	if deps.BotID == "" || deps.Worklist == nil {
		return nil, false
	}
	return deps.Worklist, true
}

const worklistUnavailable = "The work list is only available to bots."

var workItemRefSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "id": {"type": "string", "description": "The item id from your open work list (the short id is fine)."}
  },
  "required": ["id"]
}`)

var addWorkItemSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "text": {"type": "string", "description": "One concrete thing you owe the user, e.g. 'Send Dana the signed contract'."}
  },
  "required": ["text"]
}`)

var setFollowupSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "id": {"type": "string", "description": "The id of the open work item to check on."},
    "at": {"type": "string", "description": "When to check, as an RFC 3339 timestamp in UTC (e.g. 2026-12-11T09:00:00Z). Use this or in_hours."},
    "in_hours": {"type": "number", "description": "When to check, as hours from now. Use this or at."},
    "note": {"type": "string", "description": "Optional reminder to your future self about what to check."}
  },
  "required": ["id"]
}`)

// AddWorkItemTool lets a bot record something it has promised or must finish.
func AddWorkItemTool() tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name: AddWorkItemToolName,
		Description: "Add an item to your open work list when you promise something, leave a task unfinished, or are waiting on something. " +
			fmt.Sprintf("Keep items short (at most %d characters); at most %d can be open.", MaxWorkItemChars, MaxOpenWorkItems),
		Schema:     addWorkItemSchema,
		Timeout:    10 * time.Second,
		MaxRetries: tool.RetryLimit(1),
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			ops, ok := worklistGate(deps)
			if !ok {
				return tool.Text(worklistUnavailable), nil
			}
			var a struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide a "text" string`)}
			}
			text, err := ValidateWorkText(a.Text)
			if err != nil {
				return tool.Result{}, &model.ModelRetry{Err: err}
			}
			it, err := ops.Add(ctx, text)
			if res, handled, rerr := worklistResult(err); handled {
				return res, rerr
			}
			return tool.Text(fmt.Sprintf("Added to your work list as %s: %s", ShortWorkID(it.ID), it.Text)), nil
		},
	}
}

// CompleteWorkItemTool marks an item done.
func CompleteWorkItemTool() tool.Tool[Deps] {
	return refTool(CompleteWorkItemToolName,
		"Mark an item on your open work list as done once you have finished it. Its pending follow-ups are cancelled.",
		func(ops *WorklistOps) func(context.Context, string) (WorkItem, error) { return ops.Complete },
		"Completed: ")
}

// RemoveWorkItemTool drops an item that no longer applies.
func RemoveWorkItemTool() tool.Tool[Deps] {
	return refTool(RemoveWorkItemToolName,
		"Remove an item from your open work list that no longer applies (cancelled, superseded, or added by mistake).",
		func(ops *WorklistOps) func(context.Context, string) (WorkItem, error) { return ops.Remove },
		"Removed: ")
}

func refTool(name, desc string, pick func(*WorklistOps) func(context.Context, string) (WorkItem, error), verb string) tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name:        name,
		Description: desc,
		Schema:      workItemRefSchema,
		Timeout:     10 * time.Second,
		MaxRetries:  tool.RetryLimit(1),
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			ops, ok := worklistGate(deps)
			if !ok {
				return tool.Text(worklistUnavailable), nil
			}
			var a struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide the item "id"`)}
			}
			it, err := pick(ops)(ctx, strings.TrimSpace(a.ID))
			if res, handled, rerr := worklistResult(err); handled {
				return res, rerr
			}
			return tool.Text(verb + it.Text), nil
		},
	}
}

// SetFollowupTool schedules a one-shot check on an open item.
func SetFollowupTool() tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name: SetFollowupToolName,
		Description: "Schedule a one-shot follow-up on an open work item when you leave it open until a known time " +
			"(\"I'll send the contract on Friday\"). At that time you are asked to re-check the item and message the user only if it is still outstanding; " +
			"if you completed it by then, nothing is sent. The follow-up belongs to this conversation. " +
			fmt.Sprintf("Give a time with at (UTC RFC 3339) or in_hours; between %d minute and %d days ahead; at most %d pending follow-ups.",
				int(MinFollowupLead/time.Minute), int(MaxFollowupHorizon/(24*time.Hour)), MaxPendingFollowups),
		Schema:     setFollowupSchema,
		Timeout:    10 * time.Second,
		MaxRetries: tool.RetryLimit(1),
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			ops, ok := worklistGate(deps)
			if !ok {
				return tool.Text(worklistUnavailable), nil
			}
			var a struct {
				ID      string   `json:"id"`
				At      string   `json:"at"`
				InHours *float64 `json:"in_hours"`
				Note    string   `json:"note"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide the item "id" and a time ("at" or "in_hours")`)}
			}
			now := time.Now()
			at, err := followupTime(now, a.At, a.InHours)
			if err != nil {
				return tool.Result{}, &model.ModelRetry{Err: err}
			}
			note := strings.TrimSpace(a.Note)
			if utf8.RuneCountInString(note) > MaxWorkItemChars {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf("note must be at most %d characters", MaxWorkItemChars)}
			}
			f, err := ops.SetFollowup(ctx, strings.TrimSpace(a.ID), at, note)
			if res, handled, rerr := worklistResult(err); handled {
				return res, rerr
			}
			return tool.Text(fmt.Sprintf("Follow-up set for %s on %q. It stays quiet if the item is done by then.",
				f.DueAt.UTC().Format(time.RFC3339), oneLine(f.ItemText, 80))), nil
		},
	}
}

// followupTime resolves the requested time and enforces the lead/horizon bounds.
func followupTime(now time.Time, at string, inHours *float64) (time.Time, error) {
	var t time.Time
	switch {
	case strings.TrimSpace(at) != "":
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(at))
		if err != nil {
			return time.Time{}, fmt.Errorf(`"at" must be an RFC 3339 timestamp such as %s`, now.UTC().Add(24*time.Hour).Format(time.RFC3339))
		}
		t = parsed
	case inHours != nil:
		t = now.Add(time.Duration(*inHours * float64(time.Hour)))
	default:
		return time.Time{}, errors.New(`provide a time with "at" or "in_hours"`)
	}
	if t.Before(now.Add(MinFollowupLead)) {
		return time.Time{}, fmt.Errorf("the follow-up time must be at least %d minute from now (it is %s UTC now)", int(MinFollowupLead/time.Minute), now.UTC().Format(time.RFC3339))
	}
	if t.After(now.Add(MaxFollowupHorizon)) {
		return time.Time{}, fmt.Errorf("the follow-up time must be within %d days from now", int(MaxFollowupHorizon/(24*time.Hour)))
	}
	return t.UTC(), nil
}

// worklistResult maps an ops error to a tool outcome: nil is "carry on",
// a refusal becomes a normal text result, anything else a tool failure.
func worklistResult(err error) (tool.Result, bool, error) {
	if err == nil {
		return tool.Result{}, false, nil
	}
	var refusal *WorklistRefusal
	if errors.As(err, &refusal) {
		return tool.Text("Not done: " + refusal.Reason), true, nil
	}
	return tool.Result{}, true, fmt.Errorf("work list: %w", err)
}
