package budget

import "sync"

// Reservations tracks spend promised to in-flight runs, per user, in
// process. The per-user lock spans the caller's ledger read and the
// reservation so concurrent admits cannot each claim the same headroom.
// Single-instance assumption: like the server's run registry, this guards
// one process; several replicas would each hold their own view.
type Reservations struct {
	mu    sync.Mutex
	users map[string]*userHeld
}

type userHeld struct {
	mu   sync.Mutex
	held Held
	refs int
}

func NewReservations() *Reservations {
	return &Reservations{users: map[string]*userHeld{}}
}

func (r *Reservations) acquire(userID string) *userHeld {
	r.mu.Lock()
	u, ok := r.users[userID]
	if !ok {
		u = &userHeld{}
		r.users[userID] = u
	}
	u.refs++
	r.mu.Unlock()
	return u
}

func (r *Reservations) unref(userID string, u *userHeld) {
	r.mu.Lock()
	u.refs--
	if u.refs == 0 {
		delete(r.users, userID)
	}
	r.mu.Unlock()
}

// Reserve runs decide with the user's currently held totals under the
// user's lock. When decide returns a non-nil hold it is added to the user's
// totals and a release is returned; the release is idempotent and must be
// called after the run's ledger write. A nil hold admits nothing and
// returns a nil release.
func (r *Reservations) Reserve(userID string, decide func(held Held) (*Held, error)) (func(), error) {
	u := r.acquire(userID)
	u.mu.Lock()
	hold, err := decide(u.held)
	if err != nil || hold == nil {
		u.mu.Unlock()
		r.unref(userID, u)
		return nil, err
	}
	u.held.Tokens += hold.Tokens
	u.held.Micros += hold.Micros
	u.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			u.mu.Lock()
			u.held.Tokens -= hold.Tokens
			u.held.Micros -= hold.Micros
			u.mu.Unlock()
			r.unref(userID, u)
		})
	}, nil
}

// Held reports a user's currently reserved totals.
func (r *Reservations) Held(userID string) Held {
	r.mu.Lock()
	u, ok := r.users[userID]
	r.mu.Unlock()
	if !ok {
		return Held{}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.held
}

// Users reports how many users currently hold reservations (for tests).
func (r *Reservations) Users() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.users)
}
