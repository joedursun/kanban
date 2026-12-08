package kanban

import (
	"context"
	"sync"
	"time"
)

// DefaultPollInterval is the poll interval of PRAGMA data_version.
const DefaultPollInterval = 250 * time.Millisecond

// Waiter broadcasts each database change to all registrations in the process.
// It starts Watch at the first Register or Start. It is safe for concurrent use.
type Waiter struct {
	svc      *Service
	interval time.Duration

	mu      sync.Mutex
	started bool
	closed  bool
	cancel  context.CancelFunc
	rev     int64
	regs    map[*Registration]struct{}
	done    chan struct{}
}

// Registration receives the wake-ups of one caller.
type Registration struct {
	w  *Waiter
	ch chan struct{}
}

// NewWaiter returns a waiter on s. An interval of 0 means DefaultPollInterval.
// NewWaiter does not touch the database.
func NewWaiter(s *Service, interval time.Duration) *Waiter {
	if interval == 0 {
		interval = DefaultPollInterval
	}
	return &Waiter{svc: s, interval: interval, regs: map[*Registration]struct{}{}, done: make(chan struct{})}
}

// Start starts the watch if it does not run. It does nothing after Close.
func (w *Waiter) Start() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.startLocked()
}

func (w *Waiter) startLocked() error {
	if w.started || w.closed {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	changes, err := w.svc.Watch(ctx, w.interval)
	if err != nil {
		cancel()
		return err
	}
	w.started, w.cancel = true, cancel
	go w.broadcast(changes)
	return nil
}

func (w *Waiter) broadcast(changes <-chan struct{}) {
	for range changes {
		w.mu.Lock()
		w.rev++
		for r := range w.regs {
			select {
			case r.ch <- struct{}{}:
			default:
			}
		}
		w.mu.Unlock()
	}
}

// Register adds a caller and starts the watch if it does not run.
// Register before the read that the wake-up must follow.
// After Close, the registration is already stopped.
func (w *Waiter) Register() (*Registration, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.startLocked(); err != nil {
		return nil, err
	}
	r := &Registration{w: w, ch: make(chan struct{}, 1)}
	if !w.closed {
		w.regs[r] = struct{}{}
	}
	return r, nil
}

// Rev returns the number of changes that the waiter broadcast.
func (w *Waiter) Rev() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.rev
}

// Done is closed when the waiter stops.
func (w *Waiter) Done() <-chan struct{} { return w.done }

// Close stops the watch and closes Done. It is safe to call twice.
func (w *Waiter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	if w.cancel != nil {
		w.cancel()
	}
	clear(w.regs)
	close(w.done)
}

// C receives one coalesced signal after one or more changes.
func (r *Registration) C() <-chan struct{} { return r.ch }

// Done is closed when the waiter stops. It is not a change.
func (r *Registration) Done() <-chan struct{} { return r.w.done }

// Unregister removes the caller. It is safe to call twice.
func (r *Registration) Unregister() {
	r.w.mu.Lock()
	delete(r.w.regs, r)
	r.w.mu.Unlock()
}
