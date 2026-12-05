package budget

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestReserveAddsAndReleaseRestores(t *testing.T) {
	r := NewReservations()
	release, err := r.Reserve("u", func(h Held) (*Held, error) {
		if h != (Held{}) {
			t.Fatalf("initial held = %+v", h)
		}
		return &Held{Tokens: 10, Micros: 3}, nil
	})
	if err != nil || release == nil {
		t.Fatalf("reserve = %v", err)
	}
	if got := r.Held("u"); got != (Held{Tokens: 10, Micros: 3}) {
		t.Fatalf("held = %+v", got)
	}
	release()
	release() // idempotent
	if got := r.Held("u"); got != (Held{}) {
		t.Fatalf("held after release = %+v", got)
	}
	if r.Users() != 0 {
		t.Fatalf("user entries leaked: %d", r.Users())
	}
}

func TestReserveDeclinedHoldsNothing(t *testing.T) {
	r := NewReservations()
	release, err := r.Reserve("u", func(Held) (*Held, error) { return nil, nil })
	if release != nil || err != nil {
		t.Fatalf("declined reserve = %v, %v", release != nil, err)
	}
	boom := errors.New("boom")
	if _, err := r.Reserve("u", func(Held) (*Held, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("error not propagated: %v", err)
	}
	if r.Users() != 0 {
		t.Fatalf("user entries leaked: %d", r.Users())
	}
}

func TestReserveIsPerUser(t *testing.T) {
	r := NewReservations()
	relA, _ := r.Reserve("a", func(Held) (*Held, error) { return &Held{Tokens: 5}, nil })
	relB, _ := r.Reserve("b", func(h Held) (*Held, error) {
		if h.Tokens != 0 {
			t.Fatalf("user b sees user a's hold: %+v", h)
		}
		return &Held{Tokens: 7}, nil
	})
	if r.Held("a").Tokens != 5 || r.Held("b").Tokens != 7 {
		t.Fatalf("held a=%+v b=%+v", r.Held("a"), r.Held("b"))
	}
	relA()
	relB()
}

func TestConcurrentAdmitNeverOverReserves(t *testing.T) {
	const (
		limit      = 1000
		perRunCap  = 90
		goroutines = 20
	)
	r := NewReservations()
	l := Limits{DailyTokens: limit}
	var admitted, blocked atomic.Int64
	var peak atomic.Int64
	var wg sync.WaitGroup
	releases := make(chan func(), goroutines)
	start := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rel, err := r.Reserve("u", func(h Held) (*Held, error) {
				d := Admit(l, Spend{}, h, 0, perRunCap)
				if d.Blocked {
					return nil, nil
				}
				return &d.Reserve, nil
			})
			if err != nil {
				t.Error(err)
				return
			}
			if rel == nil {
				blocked.Add(1)
				return
			}
			admitted.Add(1)
			for {
				cur, old := r.Held("u").Tokens, peak.Load()
				if cur <= old || peak.CompareAndSwap(old, cur) {
					break
				}
			}
			releases <- rel
		}()
	}
	close(start)
	wg.Wait()
	close(releases)

	if peak.Load() > limit {
		t.Fatalf("over-reserved: peak %d > limit %d", peak.Load(), limit)
	}
	if got := r.Held("u").Tokens; got > limit {
		t.Fatalf("held %d exceeds limit %d", got, limit)
	}
	if admitted.Load()+blocked.Load() != goroutines {
		t.Fatalf("admitted %d + blocked %d != %d", admitted.Load(), blocked.Load(), goroutines)
	}
	if admitted.Load() < 11 { // 11 full runs of 90 fit; the 12th is trimmed to 10
		t.Fatalf("admitted only %d", admitted.Load())
	}

	for rel := range releases {
		rel()
	}
	if got := r.Held("u"); got != (Held{}) {
		t.Fatalf("release must restore headroom, held = %+v", got)
	}
	d := Admit(l, Spend{}, r.Held("u"), 0, perRunCap)
	if d.Blocked || d.Ceiling != perRunCap {
		t.Fatalf("headroom not restored: %+v", d)
	}
}
