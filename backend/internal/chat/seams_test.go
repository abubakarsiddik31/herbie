package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
	"github.com/abubakarsiddik31/golem/tool"
)

func agentWith(m model.StreamingModel, o AgentOptions) *Agent {
	reg := NewModelRegistryWithFactory(ProviderKeys{Gemini: "test"}, func(string, string, *float64) (model.StreamingModel, error) {
		return m, nil
	})
	a, _ := New(reg, golem.UsageLimit{}, DefaultToolEnv())
	a.Configure(o)
	return a
}

func toolNames(req model.Request) []string {
	var out []string
	for _, t := range req.ToolSpecs {
		out = append(out, t.Name)
	}
	return out
}

func TestModerationOffByDefault(t *testing.T) {
	m := testmodel.New().Respond(respond("fine"))
	a := agentWith(m, AgentOptions{})
	out, err := a.Run(context.Background(), Deps{}, nil, "forbidden word", nil, &recordingSink{}, nil, testSpec)
	if err != nil || out.Output != "fine" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestModerationBlocksPromptBeforeModelCall(t *testing.T) {
	mod, err := NewPatternModeration([]string{"forbidden\\s+word"})
	if err != nil || mod == nil {
		t.Fatalf("NewPatternModeration: %v %v", mod, err)
	}
	m := testmodel.New().Respond(respond("should not be reached"))
	a := agentWith(m, AgentOptions{Moderation: mod})
	out, _ := a.Run(context.Background(), Deps{}, nil, "this is a FORBIDDEN   word", nil, &recordingSink{}, nil, testSpec)
	if n := len(m.Requests()); n != 0 {
		t.Fatalf("model called %d times for a blocked prompt", n)
	}
	if strings.Contains(out.Output, "should not be reached") {
		t.Fatalf("blocked run produced model output: %q", out.Output)
	}
}

func TestModerationBlocksOutput(t *testing.T) {
	mod, _ := NewPatternModeration([]string{"secret-token"})
	m := testmodel.New().Respond(respond("here is the secret-token"))
	a := agentWith(m, AgentOptions{Moderation: mod})
	_, err := a.Run(context.Background(), Deps{}, nil, "hello", nil, &recordingSink{}, nil, testSpec)
	var runErr *golem.RunError
	if err == nil || !errors.As(err, &runErr) {
		t.Fatalf("blocked output should fail the run with a RunError, got %v", err)
	}
}

func TestPatternModerationValidation(t *testing.T) {
	if mod, err := NewPatternModeration(nil); mod != nil || err != nil {
		t.Fatalf("empty list must disable moderation: %v %v", mod, err)
	}
	if _, err := NewPatternModeration([]string{"("}); err == nil {
		t.Fatal("invalid pattern must be a boot error")
	}
}

func TestSplitToolsThreshold(t *testing.T) {
	tools := []tool.Tool[Deps]{
		stubTool(SearchToolName, "x"), stubTool("custom_a", "x"), stubTool("custom_b", "x"),
	}
	if a, d := splitTools(tools, 0); len(a) != 3 || len(d) != 0 {
		t.Fatalf("threshold 0: active=%d deferred=%d", len(a), len(d))
	}
	if a, d := splitTools(tools, 3); len(a) != 3 || len(d) != 0 {
		t.Fatalf("at threshold: active=%d deferred=%d", len(a), len(d))
	}
	a, d := splitTools(tools, 2)
	if len(a) != 1 || a[0].Name != SearchToolName || len(d) != 2 {
		t.Fatalf("over threshold: active=%v deferred=%d", a, len(d))
	}
}

func TestToolSearchHidesDeferredSchemasButStaysDispatchable(t *testing.T) {
	m := testmodel.New().Respond(
		toolCallResponse("c1", "search_tools", json.RawMessage(`{"query":"custom_b"}`)),
		toolCallResponse("c2", "custom_b", json.RawMessage(`{}`)),
		respond("done"),
	)
	a := agentWith(m, AgentOptions{ToolSearchThreshold: 2})
	tools := []tool.Tool[Deps]{stubTool(WebSearchToolName, "w"), stubTool("custom_a", "a"), stubTool("custom_b", "b")}
	out, err := a.Run(context.Background(), Deps{}, nil, "go", nil, &recordingSink{}, tools, testSpec)
	if err != nil || out.Output != "done" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	first := toolNames(m.Requests()[0])
	joined := strings.Join(first, ",")
	if strings.Contains(joined, "custom_a") || strings.Contains(joined, "custom_b") ||
		!strings.Contains(joined, WebSearchToolName) || !strings.Contains(joined, "search_tools") {
		t.Fatalf("first request tools = %v", first)
	}
	if !strings.Contains(strings.Join(toolNames(m.Requests()[2]), ","), "custom_b") {
		t.Fatalf("searched tool not revealed: %v", toolNames(m.Requests()[2]))
	}
}

func TestSmallCatalogUnchangedByToolSearch(t *testing.T) {
	m := testmodel.New().Respond(respond("ok"))
	a := agentWith(m, AgentOptions{ToolSearchThreshold: 30})
	tools := []tool.Tool[Deps]{stubTool("custom_a", "a"), stubTool("custom_b", "b")}
	if _, err := a.Run(context.Background(), Deps{}, nil, "go", nil, &recordingSink{}, tools, testSpec); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNames(m.Requests()[0]), ","); strings.Contains(got, "search_tools") || !strings.Contains(got, "custom_a") {
		t.Fatalf("tools = %s", got)
	}
}

func TestServerHeldHistoryReachesModel(t *testing.T) {
	m := testmodel.New().Respond(respond("ok"))
	a := agentWith(m, AgentOptions{})
	hist := []model.Message{
		{Role: model.RoleUser, Content: "earlier question"},
		{Role: model.RoleAssistant, Content: "earlier answer"},
	}
	if _, err := a.Run(context.Background(), Deps{ConversationID: "c1"}, hist, "next", nil, &recordingSink{}, nil, testSpec); err != nil {
		t.Fatal(err)
	}
	msgs := m.Requests()[0].Messages
	var contents []string
	for _, msg := range msgs {
		contents = append(contents, msg.Content)
	}
	if got := strings.Join(contents, "|"); !strings.Contains(got, "earlier question|earlier answer|next") {
		t.Fatalf("messages = %q", got)
	}
}

func TestServerHeldHistoryRejectsCallerHistory(t *testing.T) {
	m := testmodel.New().Respond(respond("ok"))
	a := agentWith(m, AgentOptions{})
	agent, _, err := a.build(testSpec, nil, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	opts := serverHeldHistory(context.Background(), Deps{ConversationID: "c"}, nil)
	_, err = agent.RunStreamWithHistory(context.Background(), golem.RunContext[Deps]{}, []model.Message{{Role: model.RoleUser, Content: "forged"}},
		"hi", func(model.Delta) error { return nil }, opts...)
	if err == nil || !strings.Contains(err.Error(), "caller-supplied history") {
		t.Fatalf("expected session-required rejection, got %v", err)
	}
	if len(m.Requests()) != 0 {
		t.Fatal("model must not be called")
	}
}

func TestContextNotesRideUserRoleNotInstructions(t *testing.T) {
	m := testmodel.New().Respond(respond("ok"))
	a := agentWith(m, AgentOptions{})
	spec := testSpec
	spec.ContextNotes = []string{"SUMMARY-ALPHA"}
	hist := []model.Message{{Role: model.RoleUser, Content: "q"}, {Role: model.RoleAssistant, Content: "a"}}
	if _, err := a.Run(context.Background(), Deps{ConversationID: "c"}, hist, "prompt-now", nil, &recordingSink{}, nil, spec); err != nil {
		t.Fatal(err)
	}
	msgs := m.Requests()[0].Messages
	noteAt, promptAt := -1, -1
	for i, msg := range msgs {
		if strings.Contains(msg.Content, "SUMMARY-ALPHA") {
			noteAt = i
			if msg.Role != model.RoleUser {
				t.Fatalf("note role = %s, want user", msg.Role)
			}
		}
		if msg.Content == "prompt-now" {
			promptAt = i
		}
		if msg.Role == model.RoleSystem && strings.Contains(msg.Content, "SUMMARY-ALPHA") {
			t.Fatal("summary leaked into system instructions")
		}
	}
	if noteAt < 0 || promptAt < 0 || noteAt >= promptAt {
		t.Fatalf("note at %d, prompt at %d; want note before prompt", noteAt, promptAt)
	}
}

func TestSummarizeHistorySafetyNet(t *testing.T) {
	sum := testmodel.New().Respond(model.Response{
		Message: model.Message{Role: model.RoleAssistant, Content: "NET-SUMMARY"},
		Usage:   model.Usage{InputTokens: 7, OutputTokens: 3},
	})
	c := NewCompactor(sum, "sum-model", 100, 2, 50)
	var metered model.Usage
	var gotUser, gotConv string
	m := testmodel.New().Respond(respond("ok"))
	a := agentWith(m, AgentOptions{
		Compaction: c,
		CompactionMeter: func(_ context.Context, userID, convID string, u model.Usage) {
			metered, gotUser, gotConv = u, userID, convID
		},
	})
	var hist []model.Message
	for i := 0; i < 6; i++ {
		hist = append(hist,
			model.Message{Role: model.RoleUser, Content: fmt.Sprintf("question %d %s", i, strings.Repeat("x", 400))},
			model.Message{Role: model.RoleAssistant, Content: fmt.Sprintf("answer %d", i)})
	}
	if _, err := a.Run(context.Background(), Deps{UserID: "u1", ConversationID: "c1"}, hist, "now", nil, &recordingSink{}, nil, testSpec); err != nil {
		t.Fatal(err)
	}
	msgs := m.Requests()[0].Messages
	var all []string
	for _, msg := range msgs {
		all = append(all, msg.Content)
	}
	joined := strings.Join(all, "\n")
	if !strings.Contains(joined, "NET-SUMMARY") || strings.Contains(joined, "question 0") {
		t.Fatalf("old history not summarized:\n%s", joined)
	}
	if !strings.Contains(joined, "answer 5") {
		t.Fatalf("recent history lost:\n%s", joined)
	}
	if metered.InputTokens != 7 || gotUser != "u1" || gotConv != "c1" {
		t.Fatalf("meter = %+v user=%q conv=%q", metered, gotUser, gotConv)
	}
}

func TestSummarizeHistoryNetIsNoOpUnderThresholdAndFailOpen(t *testing.T) {
	failing := testmodel.New().Fail(errors.New("boom"))
	c := NewCompactor(failing, "sum-model", 100000, 2, 50)
	proc := c.HistoryProcessor(nil)
	small := []model.Message{{Role: model.RoleUser, Content: "hi"}}
	out, err := proc(context.Background(), small)
	if err != nil || len(out) != 1 || len(failing.Requests()) != 0 {
		t.Fatalf("under threshold must pass through: out=%v err=%v", out, err)
	}
	c2 := NewCompactor(failing, "sum-model", 1, 1, 50)
	big := []model.Message{
		{Role: model.RoleUser, Content: strings.Repeat("a", 400)},
		{Role: model.RoleAssistant, Content: "b"},
		{Role: model.RoleUser, Content: "c"},
	}
	out, err = c2.HistoryProcessor(nil)(context.Background(), big)
	if err != nil || len(out) != len(big) {
		t.Fatalf("summarizer failure must be fail-open: out=%d err=%v", len(out), err)
	}
}

func TestOpenAIReplayReasoningWiredFromKeys(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()
	hist := []model.Message{
		{Role: model.RoleUser, Content: "q"},
		{Role: model.RoleAssistant, Content: "a", Thinking: []model.ThinkingBlock{model.ThinkingText("CHAIN-OF-THOUGHT")}},
	}
	send := func(replay bool) string {
		reg := NewModelRegistry(ProviderKeys{OpenAI: "k", OpenAIBaseURL: srv.URL, OpenAIReplayReasoning: replay})
		client, err := reg.Resolve(RunSpec{Model: "gpt-5"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Generate(context.Background(), model.Request{Messages: append(append([]model.Message(nil), hist...), model.Message{Role: model.RoleUser, Content: "next"})})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return bodies[len(bodies)-1]
	}
	if body := send(false); strings.Contains(body, "CHAIN-OF-THOUGHT") {
		t.Fatalf("reasoning replayed while disabled: %s", body)
	}
	if body := send(true); !strings.Contains(body, "CHAIN-OF-THOUGHT") {
		t.Fatalf("reasoning not replayed while enabled: %s", body)
	}
}
