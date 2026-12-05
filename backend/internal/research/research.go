// Package research is the deep-research pipeline: plan -> parallel web
// searches -> read sources -> verify -> cited report. It is pure orchestration
// over injected ports (model, searcher, fetcher) so the caller owns safety
// (SSRF guard, budgets, redaction, metering) and tests run offline.
//
// Progress is modelled with golem's planning types: the run's checklist is a
// planning.Plan whose steps move pending -> in_progress -> completed.
package research

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/planning"
)

const (
	StagePlan   = "plan"
	StageSearch = "search"
	StageRead   = "read"
	StageVerify = "verify"
	StageReport = "report"
	StageDone   = "done"
)

const (
	ClaimCorroborated = "corroborated"
	ClaimSingleSource = "single_source"
	ClaimContested    = "contested"
)

var (
	// ErrNoResults means no sub-query produced any web result (no provider
	// key, provider outage, or an obscure topic).
	ErrNoResults = errors.New("no web search results")
	// ErrNoEvidence means no claim survived verification against the sources.
	ErrNoEvidence = errors.New("no claim could be verified against the sources")
	// ErrBudget is returned by a metered model when the run's cap is hit.
	ErrBudget = errors.New("research run budget reached")
)

// Model is the single-shot text generation port.
type Model interface {
	Generate(ctx context.Context, req model.Request) (model.Response, error)
}

// Fetcher reads one public web page as text. Implementations own SSRF
// protection and size limits.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL string) (string, error)
}

// Limits bound one run's breadth. Zero values take the defaults.
type Limits struct {
	MaxSubQueries     int
	MaxSources        int
	MaxCharsPerSource int
	MaxClaims         int
	Concurrency       int
	FetchTimeout      time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.MaxSubQueries <= 0 {
		l.MaxSubQueries = 5
	}
	if l.MaxSources <= 0 {
		l.MaxSources = 10
	}
	if l.MaxCharsPerSource <= 0 {
		l.MaxCharsPerSource = 6000
	}
	if l.MaxClaims <= 0 {
		l.MaxClaims = 15
	}
	if l.Concurrency <= 0 {
		l.Concurrency = 4
	}
	if l.FetchTimeout <= 0 {
		l.FetchTimeout = 20 * time.Second
	}
	return l
}

// Source is one web source. Index is the 1-based citation number.
type Source struct {
	Index   int    `json:"index"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Read    bool   `json:"read"`
	text    string
}

// Claim is a verified statement with the sources that support it.
type Claim struct {
	Text    string `json:"text"`
	Sources []int  `json:"sources"`
	Status  string `json:"status"`
}

// Event is one line of the run's activity journal.
type Event struct {
	At      time.Time `json:"at"`
	Stage   string    `json:"stage"`
	Message string    `json:"message"`
}

// Progress is a self-contained snapshot of the run, safe to persist.
type Progress struct {
	Stage   string        `json:"stage"`
	Plan    planning.Plan `json:"plan"`
	Events  []Event       `json:"events"`
	Sources []Source      `json:"sources"`
	Claims  []Claim       `json:"claims"`
}

// Result is the finished run: a markdown report whose [n] citations index
// Sources (1-based, in order of first citation).
type Result struct {
	Report  string
	Sources []Source
	Claims  []Claim
	Dropped int
}

// Pipeline wires the ports. Redact scrubs fetched text before any model sees
// it; OnSearch observes each sub-query for usage accounting. Both optional.
type Pipeline struct {
	Model    Model
	Search   websearch.Searcher
	Fetch    Fetcher
	Limits   Limits
	Redact   func(string) string
	OnSearch func(ctx context.Context, query string, results int, took time.Duration)
	Now      func() time.Time
}

type run struct {
	emitMu   sync.Mutex
	p        *Pipeline
	lim      Limits
	question string
	report   func(Progress)
	mu       sync.Mutex
	prog     Progress
}

// Run executes the pipeline. report (optional) receives a snapshot after each
// state change; it must not retain or mutate shared state.
func (p *Pipeline) Run(ctx context.Context, question string, report func(Progress)) (Result, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return Result{}, errors.New("research question is empty")
	}
	if p.Model == nil || p.Search == nil {
		return Result{}, errors.New("research pipeline is not configured")
	}
	r := &run{p: p, lim: p.Limits.withDefaults(), question: question, report: report}
	r.prog.Plan = planning.Plan{Items: []planning.Item{
		{ID: "plan", Content: "Decompose the question into search queries", ActiveForm: "Planning queries", Status: planning.Pending},
		{ID: "search", Content: "Search the web", ActiveForm: "Searching the web", Status: planning.Pending},
		{ID: "read", Content: "Read the top sources", ActiveForm: "Reading sources", Status: planning.Pending},
		{ID: "verify", Content: "Verify claims across sources", ActiveForm: "Verifying claims", Status: planning.Pending},
		{ID: "report", Content: "Write the cited report", ActiveForm: "Writing the report", Status: planning.Pending},
	}}
	r.emit()

	r.begin(StagePlan)
	queries, err := r.planQueries(ctx)
	if err != nil {
		return Result{}, err
	}
	r.finish(StagePlan, fmt.Sprintf("Planned %d search queries", len(queries)))

	r.begin(StageSearch)
	sources, err := r.search(ctx, queries)
	if err != nil {
		return Result{}, err
	}
	r.finish(StageSearch, fmt.Sprintf("Found %d unique sources", len(sources)))

	r.begin(StageRead)
	r.read(ctx, sources)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	r.finish(StageRead, fmt.Sprintf("Read %d of %d sources", countRead(sources), len(sources)))

	r.begin(StageVerify)
	claims, dropped, err := r.verify(ctx, sources)
	if err != nil {
		return Result{}, err
	}
	r.finish(StageVerify, fmt.Sprintf("Verified %d claims, dropped %d weak", len(claims), dropped))

	r.begin(StageReport)
	text, err := r.write(ctx, claims, sources)
	if err != nil {
		return Result{}, err
	}
	text, cited, claims := finalizeCitations(question, text, claims, sources)
	r.finish(StageReport, fmt.Sprintf("Report cites %d sources", len(cited)))
	r.mu.Lock()
	r.prog.Stage = StageDone
	r.mu.Unlock()
	r.emit()
	return Result{Report: text, Sources: cited, Claims: claims, Dropped: dropped}, nil
}

func (r *run) now() time.Time {
	if r.p.Now != nil {
		return r.p.Now()
	}
	return time.Now()
}

func (r *run) emit() {
	if r.report == nil {
		return
	}
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	snap := Progress{Stage: r.prog.Stage}
	snap.Plan.Items = append([]planning.Item(nil), r.prog.Plan.Items...)
	snap.Events = append([]Event(nil), r.prog.Events...)
	snap.Sources = append([]Source(nil), r.prog.Sources...)
	snap.Claims = append([]Claim(nil), r.prog.Claims...)
	r.mu.Unlock()
	r.report(snap)
}

func (r *run) setStatus(id string, st planning.Status) {
	for i := range r.prog.Plan.Items {
		if r.prog.Plan.Items[i].ID == id {
			r.prog.Plan.Items[i].Status = st
		}
	}
}

func (r *run) begin(stage string) {
	r.mu.Lock()
	r.prog.Stage = stage
	r.setStatus(stage, planning.InProgress)
	r.mu.Unlock()
	r.emit()
}

func (r *run) finish(stage, msg string) {
	r.mu.Lock()
	r.setStatus(stage, planning.Completed)
	r.prog.Events = append(r.prog.Events, Event{At: r.now(), Stage: stage, Message: msg})
	r.mu.Unlock()
	r.emit()
}

func (r *run) note(stage, msg string) {
	r.mu.Lock()
	r.prog.Events = append(r.prog.Events, Event{At: r.now(), Stage: stage, Message: msg})
	r.mu.Unlock()
	r.emit()
}

func (r *run) generate(ctx context.Context, system, user string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	resp, err := r.p.Model.Generate(ctx, model.Request{Messages: []model.Message{
		{Role: model.RoleSystem, Content: system},
		{Role: model.RoleUser, Content: user},
	}})
	if err != nil {
		return "", err
	}
	return resp.Message.Content, nil
}

func countRead(sources []Source) int {
	n := 0
	for _, s := range sources {
		if s.Read {
			n++
		}
	}
	return n
}

func domainOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
