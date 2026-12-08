// Package scheduler controls the dispatch of individual rename writes.
package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
)

type Limits struct {
	MaxConcurrency int
	MinInterval    time.Duration
}

var ErrStopped = errors.New("rename dispatch stopped")

type Scheduler struct {
	mu        sync.Mutex
	providers map[string]*providerQueue
	closing   bool
	active    int
	drained   chan struct{}
	dispatch  context.Context
	stop      context.CancelFunc
}

func New(limits map[string]Limits) *Scheduler {
	ctx, stop := context.WithCancel(context.Background())
	s := &Scheduler{
		providers: make(map[string]*providerQueue, len(limits)),
		dispatch:  ctx,
		stop:      stop,
		drained:   make(chan struct{}),
	}
	close(s.drained)
	for provider, policy := range limits {
		s.providers[provider] = &providerQueue{limits: policy}
	}
	return s
}

// Accept tracks an accepted execution through its driver and cache cleanup.
func (s *Scheduler) Accept(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, nil, ErrStopped
	}
	if s.active == 0 {
		s.drained = make(chan struct{})
	}
	s.active++
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	unsubscribe := context.AfterFunc(s.dispatch, cancel)
	return ctx, func() {
		unsubscribe()
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.active--
		if s.active == 0 {
			close(s.drained)
		}
	}, nil
}

func (s *Scheduler) CloseAdmissions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
}

func (s *Scheduler) StopDispatch() { s.stop() }

func (s *Scheduler) Wait(ctx context.Context) error {
	s.mu.Lock()
	drained := s.drained
	s.mu.Unlock()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type Connection struct {
	ID       string
	Revision int
}

// Operation owns the pause state shared by all writes of one execution.
type Operation struct {
	queue    *providerQueue
	key      Connection
	ctx      context.Context
	cancel   context.CancelFunc
	shutdown context.Context
	pending  int
	stopped  bool
}

func (s *Scheduler) Operation(ctx context.Context, provider string, key Connection) *Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.providers[provider]
	if queue == nil {
		queue = &providerQueue{limits: Limits{MaxConcurrency: 1}}
		s.providers[provider] = queue
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Operation{queue: queue, key: key, ctx: ctx, cancel: cancel, shutdown: s.dispatch}
}

func (o *Operation) Parallelism() int { return o.queue.limits.MaxConcurrency }
func (o *Operation) Done() bool       { return o.ctx.Err() != nil || o.shutdown.Err() != nil }

func (o *Operation) Stop() {
	o.queue.mu.Lock()
	defer o.queue.mu.Unlock()
	o.stopped = true
	o.queue.dispatch()
	o.cancel()
}

type workKey struct{}

// Work tracks whether a file reached the write boundary and needs reconciliation.
type Work struct {
	operation *Operation
	attempted bool
	pending   bool
}

func (o *Operation) Work() (context.Context, *Work) {
	work := &Work{operation: o}
	return context.WithValue(o.ctx, workKey{}, work), work
}

func (w *Work) Attempted() bool { return w.attempted }

// Resolve releases this item's pause or stops the operation if its outcome stays unknown.
func (w *Work) Resolve(unknown bool) {
	if !w.pending && !unknown {
		return
	}
	q := w.operation.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if w.pending {
		w.operation.pending--
		w.pending = false
	}
	if unknown {
		w.operation.stopped = true
	}
	q.dispatch()
	if unknown {
		w.operation.cancel()
	}
}

// Attempt obtains permission at the actual write boundary. readyAt is the
// connection's current cooldown deadline and is read again before dispatch.
func Attempt(ctx context.Context, readyAt func() time.Time, call func(context.Context) error) (err error) {
	work, ok := ctx.Value(workKey{}).(*Work)
	if !ok {
		return call(ctx)
	}
	req := &request{ctx: ctx, work: work, readyAt: readyAt, result: make(chan error, 1)}
	q := work.operation.queue
	if err := q.acquire(req); err != nil {
		return err
	}
	work.attempted = true
	completed := false
	defer func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if fe, ok := errors.AsType[*fault.Error](err); !completed || (ok && fe.Code == fault.RenameOutcomeUnknown) {
			work.pending = true
			work.operation.pending++
		}
		q.inFlight--
		q.dispatch()
	}()
	err = call(context.WithoutCancel(ctx))
	completed = true
	return err
}

type request struct {
	ctx     context.Context
	work    *Work
	readyAt func() time.Time
	result  chan error
}

func (r *request) dispatchError() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.work.operation.stopped || r.work.operation.shutdown.Err() != nil {
		return ErrStopped
	}
	return nil
}

type connectionQueue struct {
	key      Connection
	requests []*request
}

type providerQueue struct {
	limits      Limits
	mu          sync.Mutex
	inFlight    int
	next        time.Time
	connections []connectionQueue
	last        Connection
	timer       *time.Timer
}

func (q *providerQueue) acquire(req *request) error {
	q.mu.Lock()
	key := req.work.operation.key
	index := slices.IndexFunc(q.connections, func(c connectionQueue) bool { return c.key == key })
	if index < 0 {
		index = len(q.connections)
		q.connections = append(q.connections, connectionQueue{key: key})
	}
	q.connections[index].requests = append(q.connections[index].requests, req)
	q.dispatch()
	q.mu.Unlock()

	select {
	case err := <-req.result:
		return err
	case <-req.ctx.Done():
		q.mu.Lock()
		q.dispatch()
		q.mu.Unlock()
		return <-req.result
	}
}

// dispatch runs with mu held. It grants only currently eligible attempts and
// arms one provider timer for the earliest blocked attempt that can age into readiness.
func (q *providerQueue) dispatch() {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	for q.prune(); len(q.connections) > 0 && q.inFlight < q.limits.MaxConcurrency; q.prune() {
		now := time.Now()
		start := slices.IndexFunc(q.connections, func(c connectionQueue) bool { return c.key == q.last }) + 1
		var wake time.Time
		selected := -1
		for i := range q.connections {
			index := (start + i) % len(q.connections)
			req := q.connections[index].requests[0]
			if req.work.operation.pending > 0 {
				continue
			}
			at := q.next
			if req.readyAt != nil {
				if until := req.readyAt(); until.After(at) {
					at = until
				}
			}
			if !at.After(now) {
				selected = index
				break
			}
			if wake.IsZero() || at.Before(wake) {
				wake = at
			}
		}
		if selected < 0 {
			if !wake.IsZero() {
				q.timer = time.AfterFunc(time.Until(wake), func() {
					q.mu.Lock()
					defer q.mu.Unlock()
					q.dispatch()
				})
			}
			return
		}
		conn := &q.connections[selected]
		req := conn.requests[0]
		if req.dispatchError() != nil {
			continue
		}
		conn.requests = slices.Delete(conn.requests, 0, 1)
		q.last = conn.key
		q.inFlight++
		q.next = now.Add(q.limits.MinInterval)
		req.result <- nil
	}
}

func (q *providerQueue) prune() {
	for i := range q.connections {
		conn := &q.connections[i]
		conn.requests = slices.DeleteFunc(conn.requests, func(req *request) bool {
			if err := req.dispatchError(); err != nil {
				req.result <- err
				return true
			}
			return false
		})
	}
	q.connections = slices.DeleteFunc(q.connections, func(c connectionQueue) bool { return len(c.requests) == 0 })
}
