package workflow

import (
	"context"
	"fmt"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/google/uuid"
)

const (
	// maxNodeExecutions bounds the total node executions in one run, so a
	// nested loop cannot multiply into an unbounded workload.
	maxNodeExecutions = 10000
	// maxRetryAttempts is the hard ceiling for a node's retry.maxAttempts.
	maxRetryAttempts = 10
	// maxRetryBackoff caps any single wait between retry attempts.
	maxRetryBackoff = 30 * time.Second
	// defaultLoopIterations / maxLoopIterations bound loop node iterations.
	defaultLoopIterations = 100
	maxLoopIterations     = 1000
)

// Engine executes a workflow graph given an input payload and environment.
type Engine struct {
	executors map[string]NodeExecutor
	// sleep waits between retry attempts; tests replace it to avoid real delays.
	sleep func(ctx context.Context, d time.Duration) error
}

func NewEngine(customExecutors map[string]NodeExecutor) *Engine {
	merged := make(map[string]NodeExecutor, len(DefaultExecutors)+len(customExecutors))
	for k, v := range DefaultExecutors {
		merged[k] = v
	}
	for k, v := range customExecutors {
		merged[k] = v
	}
	return &Engine{executors: merged, sleep: sleepCtx}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type RunOptions struct {
	WorkflowID    string
	RunID         string
	UserID        string
	TriggerSource string
	InputData     any
	Credentials   map[string]map[string]any
	Env           *ExecutionEnvironment
	Events        chan<- StepEvent
}

type queueItem struct {
	nodeID string
	input  any
}

// execution is the mutable state of one Execute call.
type execution struct {
	e           *Engine
	opts        RunOptions
	nodeMap     map[string]Node
	outgoing    map[string][]Edge
	result      *RunResult
	nodeOutputs map[string]any
	credSecrets []string
	steps       int
}

// Execute runs the workflow graph to completion, optionally streaming step events.
func (e *Engine) Execute(ctx context.Context, nodes []Node, edges []Edge, opts RunOptions) (*RunResult, error) {
	startTime := time.Now()
	if opts.RunID == "" {
		opts.RunID = uuid.NewString()
	}

	result := &RunResult{
		RunID:       opts.RunID,
		WorkflowID:  opts.WorkflowID,
		Status:      "running",
		Input:       opts.InputData,
		NodeResults: make(map[string]NodeExecutionResult),
	}

	if len(nodes) == 0 {
		result.Status = "success"
		result.Output = opts.InputData
		result.DurationMs = time.Since(startTime).Milliseconds()
		return result, nil
	}

	x := &execution{
		e:           e,
		opts:        opts,
		nodeMap:     make(map[string]Node, len(nodes)),
		outgoing:    make(map[string][]Edge),
		result:      result,
		nodeOutputs: make(map[string]any),
		credSecrets: CollectCredentialSecrets(opts.Credentials),
	}
	for _, n := range nodes {
		x.nodeMap[n.ID] = n
	}
	incoming := make(map[string][]Edge)
	for _, edge := range edges {
		x.outgoing[edge.Source] = append(x.outgoing[edge.Source], edge)
		incoming[edge.Target] = append(incoming[edge.Target], edge)
	}

	// Find starting nodes: triggers or nodes with no incoming edges
	var startNodes []Node
	for _, n := range nodes {
		if isTriggerType(n.Type) {
			startNodes = append(startNodes, n)
		}
	}
	if len(startNodes) == 0 {
		for _, n := range nodes {
			if len(incoming[n.ID]) == 0 {
				startNodes = append(startNodes, n)
			}
		}
	}
	if len(startNodes) == 0 {
		startNodes = append(startNodes, nodes[0])
	}

	var queue []queueItem
	for _, start := range startNodes {
		queue = append(queue, queueItem{nodeID: start.ID, input: opts.InputData})
	}

	lastOutput, _ := x.runQueue(ctx, queue, opts.InputData)

	result.DurationMs = time.Since(startTime).Milliseconds()
	if result.Status == "running" {
		result.Status = "success"
	}
	result.Output = lastOutput

	x.emit(StepEvent{Type: "run_finish", Run: result})
	return result, nil
}

func (x *execution) emit(ev StepEvent) {
	if x.opts.Events == nil {
		return
	}
	select {
	case x.opts.Events <- ev:
	default:
	}
}

func (x *execution) fail(msg string) {
	x.result.Status = "failed"
	x.result.Error = msg
}

// runQueue drains a work queue with its own visited set (so a loop body can
// run once per iteration). It returns the last successful output and whether
// the run failed.
func (x *execution) runQueue(ctx context.Context, queue []queueItem, lastOutput any) (any, bool) {
	visited := make(map[string]bool)

	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			x.fail("execution cancelled: " + err.Error())
			return lastOutput, true
		}

		curr := queue[0]
		queue = queue[1:]

		node, exists := x.nodeMap[curr.nodeID]
		if !exists || visited[node.ID] {
			continue
		}
		visited[node.ID] = true

		x.steps++
		if x.steps > maxNodeExecutions {
			x.fail(fmt.Sprintf("run exceeded %d node executions", maxNodeExecutions))
			return lastOutput, true
		}

		nodeStartTime := time.Now()
		nodeRes := NodeExecutionResult{
			NodeID:    node.ID,
			NodeName:  node.Name,
			NodeType:  node.Type,
			Status:    "running",
			Input:     curr.input,
			StartedAt: nodeStartTime,
		}
		x.emit(StepEvent{Type: "node_start", NodeID: node.ID, Result: &nodeRes})

		evalCtx := &EvalContext{
			JSON:        curr.input,
			Nodes:       x.nodeOutputs,
			Credentials: x.opts.Credentials,
		}

		executor, ok := x.e.executors[node.Type]
		if !ok {
			nodeRes.Status = "failed"
			nodeRes.Error = fmt.Sprintf("unsupported node type %q", node.Type)
			nodeRes.FinishedAt = time.Now()
			nodeRes.DurationMs = time.Since(nodeStartTime).Milliseconds()
			x.result.NodeResults[node.ID] = nodeRes
			x.fail(nodeRes.Error)
			x.emit(StepEvent{Type: "node_finish", NodeID: node.ID, Result: &nodeRes})
			return lastOutput, true
		}

		output, nextHandle, attempts, execErr := x.execWithRetry(ctx, executor, node, evalCtx)
		nodeRes.FinishedAt = time.Now()
		nodeRes.DurationMs = time.Since(nodeStartTime).Milliseconds()
		if attempts > 1 {
			nodeRes.Attempts = attempts
		}

		if execErr != nil {
			cleanErr := vault.RedactSecrets(execErr.Error(), x.credSecrets)
			nodeRes.Status = "failed"
			nodeRes.Error = cleanErr
			nodeRes.Output = vault.SanitizeValue(output, x.credSecrets)

			mode := errorMode(node)
			if mode == "fail" || ctx.Err() != nil {
				x.result.NodeResults[node.ID] = nodeRes
				x.fail(cleanErr)
				x.emit(StepEvent{Type: "node_finish", NodeID: node.ID, Result: &nodeRes})
				return lastOutput, true
			}

			// Handled failure: the run carries on. The error is exposed as
			// the node's output so downstream nodes can read {{ $json.error }}.
			errOut := map[string]any{"error": cleanErr, "nodeId": node.ID, "nodeName": node.Name}
			nodeRes.Handled = true
			x.result.NodeResults[node.ID] = nodeRes
			x.nodeOutputs[node.ID] = errOut
			if node.Name != "" {
				x.nodeOutputs[node.Name] = errOut
			}
			x.emit(StepEvent{Type: "node_finish", NodeID: node.ID, Result: &nodeRes})
			for _, edge := range x.outgoing[node.ID] {
				if mode == "branch" && edge.SourceHandle != HandleError {
					continue
				}
				if mode == "continue" && edge.SourceHandle == HandleError {
					continue
				}
				queue = append(queue, queueItem{nodeID: edge.Target, input: errOut})
			}
			continue
		}

		cleanOutput := vault.SanitizeValue(output, x.credSecrets)
		nodeRes.Status = "success"
		nodeRes.Output = cleanOutput

		// Store output indexed by ID and by Name
		x.nodeOutputs[node.ID] = output
		if node.Name != "" {
			x.nodeOutputs[node.Name] = output
		}

		if node.Type == "loop" {
			final, iterations, failed := x.runLoop(ctx, node, output)
			nodeRes.Iterations = iterations
			if failed {
				nodeRes.Status = "failed"
				nodeRes.Error = x.result.Error
				x.result.NodeResults[node.ID] = nodeRes
				x.emit(StepEvent{Type: "node_finish", NodeID: node.ID, Result: &nodeRes})
				return lastOutput, true
			}
			output = final
			cleanOutput = vault.SanitizeValue(final, x.credSecrets)
			nodeRes.Output = cleanOutput
			x.nodeOutputs[node.ID] = final
			if node.Name != "" {
				x.nodeOutputs[node.Name] = final
			}
			nextHandle = HandleDone
		}

		x.result.NodeResults[node.ID] = nodeRes
		lastOutput = cleanOutput

		// Capture webhook_response if present
		if node.Type == "webhook_response" {
			if respMap, ok := output.(map[string]any); ok {
				status, _ := respMap["statusCode"].(int)
				headers, _ := respMap["headers"].(map[string]string)
				x.result.Response = &WebhookResponse{
					StatusCode: status,
					Headers:    headers,
					Body:       respMap["body"],
				}
			}
		}

		x.emit(StepEvent{Type: "node_finish", NodeID: node.ID, Result: &nodeRes})

		// Enqueue downstream nodes based on branching
		for _, edge := range x.outgoing[node.ID] {
			if edge.SourceHandle == HandleError {
				continue // error edges only fire when the node failed
			}
			if node.Type == "loop" && edge.SourceHandle == HandleBody {
				continue // body edges were consumed by the loop
			}
			// If branching handle is set (e.g. condition node returning "true" or "false")
			if nextHandle != "" && edge.SourceHandle != "" && edge.SourceHandle != nextHandle {
				continue
			}
			queue = append(queue, queueItem{nodeID: edge.Target, input: output})
		}
	}
	return lastOutput, false
}

// runLoop executes a loop node's body once per item. It returns the loop's
// final output ({items, results, count}), the iteration count, and whether
// the run failed.
func (x *execution) runLoop(ctx context.Context, node Node, seed any) (any, int, bool) {
	seedMap, _ := seed.(map[string]any)
	items, _ := seedMap["items"].([]any)

	var bodyTargets []string
	for _, edge := range x.outgoing[node.ID] {
		if edge.SourceHandle == HandleBody {
			bodyTargets = append(bodyTargets, edge.Target)
		}
	}

	results := make([]any, 0, len(items))
	for i, item := range items {
		iterInput := map[string]any{"item": item, "index": i, "total": len(items)}
		var q []queueItem
		for _, t := range bodyTargets {
			q = append(q, queueItem{nodeID: t, input: iterInput})
		}
		last, failed := x.runQueue(ctx, q, iterInput)
		if failed {
			return nil, i + 1, true
		}
		results = append(results, last)
	}
	return map[string]any{"items": items, "results": results, "count": len(items)}, len(items), false
}

// execWithRetry runs an executor, re-running it per the node's retry config.
// It returns the last output/handle, the number of attempts made, and the
// final error (nil on success).
func (x *execution) execWithRetry(ctx context.Context, executor NodeExecutor, node Node, evalCtx *EvalContext) (any, string, int, error) {
	cfg := ParseRetryConfig(node)
	var (
		out    any
		handle string
		err    error
	)
	for attempt := 1; ; attempt++ {
		out, handle, err = executor(ctx, node, evalCtx, x.opts.Env)
		if err == nil || attempt >= cfg.MaxAttempts || ctx.Err() != nil {
			return out, handle, attempt, err
		}
		if serr := x.e.sleep(ctx, cfg.Backoff(attempt)); serr != nil {
			return out, handle, attempt, err
		}
	}
}

// Edge source handles with engine-defined meaning.
const (
	HandleError = "error" // fires when the node failed and onError is "branch"
	HandleBody  = "body"  // loop body
	HandleDone  = "done"  // loop continuation
)

// errorMode normalizes node.data.onError to fail | continue | branch.
func errorMode(node Node) string {
	switch v, _ := node.Data["onError"].(string); v {
	case "continue", "branch":
		return v
	default:
		return "fail"
	}
}

// RetryConfig is a node's retry policy (node.data.retry).
type RetryConfig struct {
	MaxAttempts int           // total attempts including the first (>=1)
	Delay       time.Duration // wait before the first retry
	Factor      float64       // multiplier applied per further retry (>=1)
}

// ParseRetryConfig reads node.data.retry = {maxAttempts, delayMs, backoffFactor},
// clamping every value to a safe range. Absent config means a single attempt.
func ParseRetryConfig(node Node) RetryConfig {
	cfg := RetryConfig{MaxAttempts: 1, Factor: 2}
	raw, _ := node.Data["retry"].(map[string]any)
	if raw == nil {
		return cfg
	}
	if n, ok := toFloat(raw["maxAttempts"]); ok {
		cfg.MaxAttempts = int(n)
	}
	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 1
	}
	if cfg.MaxAttempts > maxRetryAttempts {
		cfg.MaxAttempts = maxRetryAttempts
	}
	if n, ok := toFloat(raw["delayMs"]); ok && n > 0 {
		cfg.Delay = time.Duration(n) * time.Millisecond
	}
	if n, ok := toFloat(raw["backoffFactor"]); ok && n >= 1 {
		cfg.Factor = n
	}
	return cfg
}

// Backoff returns the wait after the given failed attempt (1-based).
func (c RetryConfig) Backoff(attempt int) time.Duration {
	d := float64(c.Delay)
	for i := 1; i < attempt; i++ {
		d *= c.Factor
		if d > float64(maxRetryBackoff) {
			break
		}
	}
	if d > float64(maxRetryBackoff) {
		return maxRetryBackoff
	}
	return time.Duration(d)
}

func isTriggerType(nodeType string) bool {
	switch nodeType {
	case "manual", "trigger_manual", "webhook", "trigger_webhook", "chat_agent", "trigger_chat",
		"schedule", "trigger_schedule":
		return true
	default:
		return false
	}
}
