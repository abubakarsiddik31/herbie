package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// testEngine returns an engine with custom executors and no real sleeping;
// the recorded sleeps are returned for backoff assertions.
func testEngine(custom map[string]NodeExecutor) (*Engine, *[]time.Duration) {
	e := NewEngine(custom)
	var sleeps []time.Duration
	e.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		return nil
	}
	return e, &sleeps
}

func echo(tag string) NodeExecutor {
	return func(_ context.Context, _ Node, ec *EvalContext, _ *ExecutionEnvironment) (any, string, error) {
		return map[string]any{"tag": tag, "in": ec.JSON}, "", nil
	}
}

func TestRetrySucceedsAfterTransientFailures(t *testing.T) {
	calls := 0
	e, sleeps := testEngine(map[string]NodeExecutor{
		"flaky": func(context.Context, Node, *EvalContext, *ExecutionEnvironment) (any, string, error) {
			calls++
			if calls < 3 {
				return nil, "", errors.New("boom")
			}
			return map[string]any{"ok": true}, "", nil
		},
	})
	nodes := []Node{
		{ID: "t", Type: "manual"},
		{ID: "f", Type: "flaky", Data: map[string]any{"retry": map[string]any{"maxAttempts": 5, "delayMs": 100, "backoffFactor": 3}}},
	}
	res, _ := e.Execute(context.Background(), nodes, []Edge{{ID: "e", Source: "t", Target: "f"}}, RunOptions{InputData: map[string]any{}})
	if res.Status != "success" || calls != 3 {
		t.Fatalf("status=%s calls=%d err=%s", res.Status, calls, res.Error)
	}
	if got := res.NodeResults["f"].Attempts; got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	want := []time.Duration{100 * time.Millisecond, 300 * time.Millisecond}
	if len(*sleeps) != 2 || (*sleeps)[0] != want[0] || (*sleeps)[1] != want[1] {
		t.Fatalf("backoff = %v, want %v", *sleeps, want)
	}
}

func TestRetryExhaustedFailsRun(t *testing.T) {
	calls := 0
	e, _ := testEngine(map[string]NodeExecutor{
		"bad": func(context.Context, Node, *EvalContext, *ExecutionEnvironment) (any, string, error) {
			calls++
			return nil, "", errors.New("always")
		},
	})
	nodes := []Node{{ID: "b", Type: "bad", Data: map[string]any{"retry": map[string]any{"maxAttempts": 3}}}}
	res, _ := e.Execute(context.Background(), nodes, nil, RunOptions{})
	if res.Status != "failed" || calls != 3 || res.NodeResults["b"].Attempts != 3 {
		t.Fatalf("status=%s calls=%d attempts=%d", res.Status, calls, res.NodeResults["b"].Attempts)
	}
}

func TestRetryConfigClamped(t *testing.T) {
	n := Node{Data: map[string]any{"retry": map[string]any{"maxAttempts": 9999, "delayMs": 20000, "backoffFactor": 10}}}
	cfg := ParseRetryConfig(n)
	if cfg.MaxAttempts != maxRetryAttempts {
		t.Fatalf("maxAttempts = %d", cfg.MaxAttempts)
	}
	if cfg.Backoff(5) != maxRetryBackoff {
		t.Fatalf("backoff not capped: %v", cfg.Backoff(5))
	}
	if ParseRetryConfig(Node{}).MaxAttempts != 1 {
		t.Fatal("default should be a single attempt")
	}
}

func TestRetryStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	e := NewEngine(map[string]NodeExecutor{
		"bad": func(context.Context, Node, *EvalContext, *ExecutionEnvironment) (any, string, error) {
			calls++
			cancel()
			return nil, "", errors.New("x")
		},
	})
	nodes := []Node{{ID: "b", Type: "bad", Data: map[string]any{"retry": map[string]any{"maxAttempts": 5, "delayMs": 1000}}}}
	res, _ := e.Execute(ctx, nodes, nil, RunOptions{})
	if res.Status != "failed" || calls != 1 {
		t.Fatalf("status=%s calls=%d", res.Status, calls)
	}
}

func errorGraph(onError string) ([]Node, []Edge) {
	nodes := []Node{
		{ID: "t", Type: "manual"},
		{ID: "bad", Name: "Bad", Type: "bad", Data: map[string]any{"onError": onError}},
		{ID: "ok", Type: "echo", Name: "OK path"},
		{ID: "rescue", Type: "echo", Name: "Rescue path"},
	}
	edges := []Edge{
		{ID: "e1", Source: "t", Target: "bad"},
		{ID: "e2", Source: "bad", Target: "ok"},
		{ID: "e3", Source: "bad", Target: "rescue", SourceHandle: "error"},
	}
	return nodes, edges
}

var badExec = map[string]NodeExecutor{
	"bad": func(context.Context, Node, *EvalContext, *ExecutionEnvironment) (any, string, error) {
		return nil, "", errors.New("upstream down")
	},
	"echo": echo("echo"),
}

func TestErrorBranchRoutesToErrorEdge(t *testing.T) {
	e, _ := testEngine(badExec)
	nodes, edges := errorGraph("branch")
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "success" {
		t.Fatalf("handled error should not fail the run: %s %s", res.Status, res.Error)
	}
	if !res.NodeResults["bad"].Handled || res.NodeResults["bad"].Status != "failed" {
		t.Fatalf("bad node = %+v", res.NodeResults["bad"])
	}
	if _, ran := res.NodeResults["rescue"]; !ran {
		t.Fatal("error edge target did not run")
	}
	if _, ran := res.NodeResults["ok"]; ran {
		t.Fatal("success edge must not run after a branched error")
	}
	in := res.NodeResults["rescue"].Input.(map[string]any)
	if in["error"] != "upstream down" {
		t.Fatalf("rescue input = %v", in)
	}
}

func TestErrorContinueSkipsErrorEdge(t *testing.T) {
	e, _ := testEngine(badExec)
	nodes, edges := errorGraph("continue")
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "success" {
		t.Fatalf("status = %s", res.Status)
	}
	if _, ran := res.NodeResults["ok"]; !ran {
		t.Fatal("continue should follow normal edges")
	}
	if _, ran := res.NodeResults["rescue"]; ran {
		t.Fatal("continue must not follow the error edge")
	}
}

func TestErrorDefaultFailsAndSuccessSkipsErrorEdge(t *testing.T) {
	e, _ := testEngine(badExec)
	nodes, edges := errorGraph("")
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "failed" || !strings.Contains(res.Error, "upstream down") {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}

	// A succeeding node never fires its error edge.
	nodes[1].Type = "echo"
	nodes[1].Data = map[string]any{"onError": "branch"}
	res, _ = e.Execute(context.Background(), nodes, edges, RunOptions{})
	if _, ran := res.NodeResults["rescue"]; ran {
		t.Fatal("error edge fired on success")
	}
	if _, ran := res.NodeResults["ok"]; !ran {
		t.Fatal("normal edge should run on success")
	}
}

func TestRetryThenErrorBranch(t *testing.T) {
	calls := 0
	e, _ := testEngine(map[string]NodeExecutor{
		"bad": func(context.Context, Node, *EvalContext, *ExecutionEnvironment) (any, string, error) {
			calls++
			return nil, "", errors.New("nope")
		},
		"echo": echo("echo"),
	})
	nodes, edges := errorGraph("branch")
	nodes[1].Data["retry"] = map[string]any{"maxAttempts": 2}
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if calls != 2 || res.NodeResults["bad"].Attempts != 2 || res.NodeResults["rescue"].Status != "success" {
		t.Fatalf("calls=%d res=%+v", calls, res.NodeResults)
	}
}

func loopGraph(loopData map[string]any) ([]Node, []Edge) {
	nodes := []Node{
		{ID: "t", Type: "manual"},
		{ID: "loop", Name: "Each", Type: "loop", Data: loopData},
		{ID: "body", Name: "Body", Type: "code_transform", Data: map[string]any{
			"fields": map[string]any{"doubled": "{{ $json.item }}", "i": "{{ $json.index }}"},
		}},
		{ID: "after", Type: "echo"},
	}
	edges := []Edge{
		{ID: "e1", Source: "t", Target: "loop"},
		{ID: "e2", Source: "loop", Target: "body", SourceHandle: "body"},
		{ID: "e3", Source: "loop", Target: "after", SourceHandle: "done"},
	}
	return nodes, edges
}

func TestLoopRunsBodyPerItemThenDone(t *testing.T) {
	e, _ := testEngine(map[string]NodeExecutor{"echo": echo("after")})
	nodes, edges := loopGraph(map[string]any{"items": "{{ $json.list }}"})
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{
		InputData: map[string]any{"list": []any{"a", "b", "c"}},
	})
	if res.Status != "success" {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
	lr := res.NodeResults["loop"]
	if lr.Iterations != 3 {
		t.Fatalf("iterations = %d", lr.Iterations)
	}
	out := lr.Output.(map[string]any)
	results := out["results"].([]any)
	if len(results) != 3 {
		t.Fatalf("results = %v", results)
	}
	if results[2].(map[string]any)["doubled"] != "c" {
		t.Fatalf("last result = %v", results[2])
	}
	after := res.NodeResults["after"]
	if after.Status != "success" {
		t.Fatal("done edge did not run")
	}
	if after.Input.(map[string]any)["count"] != 3 {
		t.Fatalf("done input = %v", after.Input)
	}
}

func TestLoopCountAndEmpty(t *testing.T) {
	e, _ := testEngine(map[string]NodeExecutor{"echo": echo("after")})
	nodes, edges := loopGraph(map[string]any{"count": 4})
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.NodeResults["loop"].Iterations != 4 {
		t.Fatalf("iterations = %d", res.NodeResults["loop"].Iterations)
	}

	nodes, edges = loopGraph(map[string]any{"items": []any{}})
	res, _ = e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "success" || res.NodeResults["after"].Status != "success" {
		t.Fatalf("empty loop should still continue: %+v", res)
	}
	if _, ran := res.NodeResults["body"]; ran {
		t.Fatal("body ran for empty loop")
	}
}

func TestLoopLimitsAndBadItems(t *testing.T) {
	e, _ := testEngine(map[string]NodeExecutor{"echo": echo("after")})
	nodes, edges := loopGraph(map[string]any{"count": 50, "maxIterations": 10})
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "failed" || !strings.Contains(res.Error, "maxIterations") {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
	nodes, edges = loopGraph(map[string]any{"items": "not-an-array"})
	res, _ = e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "failed" || !strings.Contains(res.Error, "array") {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
}

func TestLoopBodyFailureFailsRunAndErrorBranchRecovers(t *testing.T) {
	e, _ := testEngine(map[string]NodeExecutor{
		"echo": echo("after"),
		"bad": func(_ context.Context, _ Node, ec *EvalContext, _ *ExecutionEnvironment) (any, string, error) {
			if m, _ := ec.JSON.(map[string]any); m["index"] == 1 {
				return nil, "", errors.New("item 1 broke")
			}
			return map[string]any{"ok": true}, "", nil
		},
	})
	nodes, edges := loopGraph(map[string]any{"count": 3})
	nodes[2].Type = "bad"
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "failed" || res.NodeResults["loop"].Status != "failed" {
		t.Fatalf("status=%s loop=%+v", res.Status, res.NodeResults["loop"])
	}
	if _, ran := res.NodeResults["after"]; ran {
		t.Fatal("continuation ran after a failed loop")
	}

	nodes[2].Data = map[string]any{"onError": "continue"}
	res, _ = e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "success" || res.NodeResults["loop"].Iterations != 3 {
		t.Fatalf("handled body error should not fail loop: %+v", res)
	}
}

func TestNestedLoopsAreBounded(t *testing.T) {
	e, _ := testEngine(nil)
	nodes := []Node{
		{ID: "t", Type: "manual"},
		{ID: "outer", Type: "loop", Data: map[string]any{"count": 100}},
		{ID: "inner", Type: "loop", Data: map[string]any{"count": 100}},
		{ID: "leaf", Type: "code_transform", Data: map[string]any{"fields": map[string]any{"x": 1}}},
	}
	edges := []Edge{
		{ID: "1", Source: "t", Target: "outer"},
		{ID: "2", Source: "outer", Target: "inner", SourceHandle: "body"},
		{ID: "3", Source: "inner", Target: "leaf", SourceHandle: "body"},
	}
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{})
	if res.Status != "failed" || !strings.Contains(res.Error, "node executions") {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
}

func TestScheduleTriggerIsStartNode(t *testing.T) {
	e, _ := testEngine(map[string]NodeExecutor{"echo": echo("x")})
	nodes := []Node{
		{ID: "orphan", Type: "echo"}, // no incoming edges, but not a trigger
		{ID: "s", Type: "schedule"},
		{ID: "n", Type: "echo"},
	}
	edges := []Edge{{ID: "e", Source: "s", Target: "n"}}
	res, _ := e.Execute(context.Background(), nodes, edges, RunOptions{InputData: map[string]any{"scheduled": true}})
	if _, ran := res.NodeResults["orphan"]; ran {
		t.Fatal("non-trigger root should not start when a schedule trigger exists")
	}
	if res.NodeResults["n"].Status != "success" {
		t.Fatalf("results = %+v", res.NodeResults)
	}
}
