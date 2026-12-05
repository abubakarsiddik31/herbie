// Package health probes backing services for readiness. Each dependency is
// checked in parallel under its own deadline, failures are reduced to a short
// kind that is safe to expose publicly, and results are coalesced and cached
// so a readiness endpoint cannot be used to stampede a struggling dependency.
package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	StatusOK       = "ok"
	StatusDown     = "down"
	StatusDisabled = "disabled"

	ReportReady    = "ready"
	ReportDegraded = "degraded"
	ReportUnready  = "unready"
)

// Check is one dependency probe. A nil Ping marks the dependency disabled:
// it is reported but never probed. Hard dependencies make the service
// unready when down; soft ones only degrade it.
type Check struct {
	Name string
	Hard bool
	Ping func(ctx context.Context) error
}

type Result struct {
	Status    string `json:"status"`
	Hard      bool   `json:"hard"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

type Report struct {
	Status string            `json:"status"`
	Checks map[string]Result `json:"checks"`
}

// Ready reports whether the service should receive traffic.
func (r Report) Ready() bool { return r.Status != ReportUnready }

// KindError tags an error with the short, non-sensitive kind that Kind
// returns, for failures the generic classifier cannot recognise.
type KindError struct {
	K   string
	Err error
}

func (e *KindError) Error() string      { return e.K + ": " + e.Err.Error() }
func (e *KindError) Unwrap() error      { return e.Err }
func (e *KindError) HealthKind() string { return e.K }

func WithKind(kind string, err error) error { return &KindError{K: kind, Err: err} }

// Kind reduces an error to a short label. It never returns the error text:
// dependency errors embed URLs, hostnames and sometimes credentials.
func Kind(err error) string {
	var tagged interface{ HealthKind() string }
	if errors.As(err, &tagged) {
		return tagged.HealthKind()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "refused"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return "unreachable"
	}
	return "error"
}

// Run probes every check in parallel, each bounded by timeout. A probe that
// ignores its context is abandoned at the deadline, so Run never takes
// meaningfully longer than timeout.
func Run(ctx context.Context, checks []Check, timeout time.Duration) Report {
	results := make(map[string]Result, len(checks))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range checks {
		if c.Ping == nil {
			mu.Lock()
			results[c.Name] = Result{Status: StatusDisabled, Hard: c.Hard}
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(c Check) {
			defer wg.Done()
			res := probe(ctx, c, timeout)
			mu.Lock()
			results[c.Name] = res
			mu.Unlock()
		}(c)
	}
	wg.Wait()
	return Report{Status: overall(results), Checks: results}
}

func probe(ctx context.Context, c Check, timeout time.Duration) Result {
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("probe panic: %v", r)
			}
		}()
		done <- c.Ping(pctx)
	}()
	var err error
	select {
	case err = <-done:
	case <-pctx.Done():
		err = pctx.Err()
	}
	res := Result{Status: StatusOK, Hard: c.Hard, LatencyMs: time.Since(start).Milliseconds()}
	if err != nil {
		res.Status = StatusDown
		res.Error = Kind(err)
	}
	return res
}

func overall(results map[string]Result) string {
	status := ReportReady
	for _, r := range results {
		if r.Status != StatusDown {
			continue
		}
		if r.Hard {
			return ReportUnready
		}
		status = ReportDegraded
	}
	return status
}

// Names returns the check names in stable order.
func (r Report) Names() []string {
	names := make([]string, 0, len(r.Checks))
	for n := range r.Checks {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Checker serves readiness with a short cache and request coalescing:
// concurrent callers share one probe round, and callers within ttl of the
// last round get its result without touching the dependencies at all.
type Checker struct {
	checks  []Check
	timeout time.Duration
	ttl     time.Duration
	now     func() time.Time

	group singleflight.Group
	mu    sync.RWMutex
	last  Report
	at    time.Time
	have  bool
}

func NewChecker(checks []Check, timeout, ttl time.Duration) *Checker {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Checker{checks: checks, timeout: timeout, ttl: ttl, now: time.Now}
}

// Report returns a fresh-enough readiness report. The probe round is
// detached from the caller's context (one impatient caller must not fail
// the round for the others); the caller still stops waiting when its own
// context ends.
func (c *Checker) Report(ctx context.Context) Report {
	if rep, ok := c.cached(); ok {
		return rep
	}
	ch := c.group.DoChan("ready", func() (any, error) {
		if rep, ok := c.cached(); ok {
			return rep, nil
		}
		rep := Run(context.WithoutCancel(ctx), c.checks, c.timeout)
		c.mu.Lock()
		c.last, c.at, c.have = rep, c.now(), true
		c.mu.Unlock()
		return rep, nil
	})
	select {
	case res := <-ch:
		return res.Val.(Report)
	case <-ctx.Done():
		if rep, ok := c.Last(); ok {
			return rep
		}
		return Report{Status: ReportUnready, Checks: map[string]Result{}}
	}
}

func (c *Checker) cached() (Report, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.have && c.now().Sub(c.at) < c.ttl {
		return c.last, true
	}
	return Report{}, false
}

// Last returns the most recent report without probing anything.
func (c *Checker) Last() (Report, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.last, c.have
}
