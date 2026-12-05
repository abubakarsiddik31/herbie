package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func ok(context.Context) error { return nil }

func failing(err error) func(context.Context) error {
	return func(context.Context) error { return err }
}

func TestRunStatuses(t *testing.T) {
	cases := []struct {
		name   string
		checks []Check
		want   string
	}{
		{"all ok", []Check{{"postgres", true, ok}, {"weaviate", true, ok}}, ReportReady},
		{"soft down degrades", []Check{{"postgres", true, ok}, {"weaviate", false, failing(errors.New("x"))}}, ReportDegraded},
		{"hard down is unready", []Check{{"postgres", true, failing(errors.New("x"))}, {"weaviate", false, ok}}, ReportUnready},
		{"hard beats soft", []Check{{"postgres", true, failing(errors.New("x"))}, {"weaviate", false, failing(errors.New("y"))}}, ReportUnready},
		{"disabled is ignored", []Check{{"postgres", true, ok}, {"minio", true, nil}}, ReportReady},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep := Run(context.Background(), c.checks, time.Second)
			if rep.Status != c.want {
				t.Fatalf("status = %s, want %s (%+v)", rep.Status, c.want, rep.Checks)
			}
			if rep.Ready() != (c.want != ReportUnready) {
				t.Fatalf("Ready() = %v", rep.Ready())
			}
		})
	}
}

func TestRunMarksDisabledWithoutProbing(t *testing.T) {
	rep := Run(context.Background(), []Check{{Name: "minio", Hard: true}}, time.Second)
	if got := rep.Checks["minio"]; got.Status != StatusDisabled || !got.Hard {
		t.Fatalf("minio = %+v", got)
	}
}

func TestRunHangingDependencyReturnsUnderTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	checks := []Check{
		{"postgres", true, ok},
		{"respects-ctx", false, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }},
		{"ignores-ctx", false, func(context.Context) error { <-release; return nil }},
	}
	start := time.Now()
	rep := Run(context.Background(), checks, 100*time.Millisecond)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Run took %s with a 100ms timeout", took)
	}
	for _, n := range []string{"respects-ctx", "ignores-ctx"} {
		if r := rep.Checks[n]; r.Status != StatusDown || r.Error != "timeout" {
			t.Fatalf("%s = %+v", n, r)
		}
	}
	if rep.Status != ReportDegraded {
		t.Fatalf("status = %s", rep.Status)
	}
}

func TestRunPanickingProbeIsContained(t *testing.T) {
	rep := Run(context.Background(), []Check{{"weaviate", false, func(context.Context) error { panic("boom") }}}, time.Second)
	if rep.Checks["weaviate"].Status != StatusDown {
		t.Fatalf("report = %+v", rep)
	}
}

func TestKindNeverLeaksErrorText(t *testing.T) {
	secret := "postgres://user:hunter2@db.internal:5432/herbie"
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"deadline", fmt.Errorf("ping %s: %w", secret, context.DeadlineExceeded), "timeout"},
		{"canceled", context.Canceled, "canceled"},
		{"refused", &net.OpError{Op: "dial", Err: fmt.Errorf("connect %s: %w", secret, syscall.ECONNREFUSED)}, "refused"},
		{"dns", &net.DNSError{Err: "no such host " + secret, Name: "db.internal"}, "dns"},
		{"op error", &net.OpError{Op: "read", Err: errors.New(secret)}, "unreachable"},
		{"tagged", WithKind("bucket_missing", errors.New(secret)), "bucket_missing"},
		{"unknown", errors.New(secret), "error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Kind(c.err)
			if got != c.want {
				t.Fatalf("Kind = %q, want %q", got, c.want)
			}
			if strings.Contains(got, "hunter2") || strings.Contains(got, "db.internal") {
				t.Fatalf("kind leaks error text: %q", got)
			}
		})
	}
}

func TestRunReportsSanitisedError(t *testing.T) {
	rep := Run(context.Background(), []Check{{"postgres", true, failing(errors.New("dial tcp 10.0.0.5:5432: password=hunter2"))}}, time.Second)
	r := rep.Checks["postgres"]
	if r.Status != StatusDown || r.Error != "error" {
		t.Fatalf("postgres = %+v", r)
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestCheckerCoalescesConcurrentCallers(t *testing.T) {
	var calls atomic.Int32
	gate := make(chan struct{})
	c := NewChecker([]Check{{"postgres", true, func(context.Context) error {
		calls.Add(1)
		<-gate
		return nil
	}}}, time.Second, 2*time.Second)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rep := c.Report(context.Background()); rep.Status != ReportReady {
				t.Errorf("status = %s", rep.Status)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("pings = %d, want 1 for 50 concurrent callers", n)
	}
}

func TestCheckerCachesWithinTTL(t *testing.T) {
	var calls atomic.Int32
	clk := &clock{t: time.Unix(1000, 0)}
	c := NewChecker([]Check{{"postgres", true, func(context.Context) error { calls.Add(1); return nil }}}, time.Second, 2*time.Second)
	c.now = clk.now

	c.Report(context.Background())
	clk.advance(time.Second)
	c.Report(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("pings within ttl = %d, want 1", calls.Load())
	}
	clk.advance(2 * time.Second)
	c.Report(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("pings after ttl = %d, want 2", calls.Load())
	}
}

func TestCheckerLastAndImpatientCaller(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	c := NewChecker([]Check{{"postgres", true, func(context.Context) error { <-gate; return nil }}}, 5*time.Second, time.Second)
	if _, ok := c.Last(); ok {
		t.Fatal("Last before any probe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	rep := c.Report(ctx)
	if time.Since(start) > time.Second {
		t.Fatal("impatient caller waited for the probe")
	}
	if rep.Status != ReportUnready {
		t.Fatalf("status = %s", rep.Status)
	}
}
