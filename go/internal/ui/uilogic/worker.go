package uilogic

import (
	"context"
	"sync"
)

// Deliver hands a function to the GTK main loop (glib.IdleAdd in the program, a direct call or a queue in tests).
type Deliver func(func())

// Worker is explorer.ExplorerWorker: the requests of the Explorer and the Details panel run in order on
// one goroutine (one request to the ELN at a time); the answers come back through deliver on the main
// loop. Reset drops the queued requests and the answers still on their way (a refresh); Close ends it.
type Worker struct {
	deliver Deliver

	mu         sync.Mutex
	cond       *sync.Cond
	queue      []job
	generation int
	closed     bool
	cancel     context.CancelFunc
	finished   chan struct{}
}

type job struct {
	generation int
	work       func(ctx context.Context) (any, error)
	done       func(any)
	failed     func(error)
}

// NewWorker starts the worker goroutine.
func NewWorker(deliver Deliver) *Worker {
	w := &Worker{deliver: deliver, finished: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	go w.loop()
	return w
}

// Request queues work; done or failed (never both) is called on the main loop unless the worker was
// reset or closed meanwhile.
func (w *Worker) Request(work func(ctx context.Context) (any, error), done func(any), failed func(error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.queue = append(w.queue, job{generation: w.generation, work: work, done: done, failed: failed})
	w.cond.Signal()
}

// Reset forgets queued requests and drops late answers. The running request finishes (its answer is
// dropped): it may be a download the Details panel started, which an Explorer refresh must not cut
// off — the Python app's helper finished it too. Only Close cancels it; a hung request ends by the
// eln client's own timeouts.
func (w *Worker) Reset() {
	w.mu.Lock()
	w.generation++
	w.queue = nil
	w.mu.Unlock()
}

// Generation is the number bumped by Reset.
func (w *Worker) Generation() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation
}

// Close ends the worker; nothing is delivered afterwards.
func (w *Worker) Close() {
	w.mu.Lock()
	w.closed = true
	w.queue = nil
	if w.cancel != nil {
		w.cancel()
	}
	w.cond.Broadcast()
	w.mu.Unlock()
}

func (w *Worker) loop() {
	defer close(w.finished)
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.cond.Wait()
		}
		if w.closed {
			w.mu.Unlock()
			return
		}
		next := w.queue[0]
		w.queue = w.queue[1:]
		ctx, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		w.mu.Unlock()

		result, err := safely(ctx, next.work)
		cancel()

		w.mu.Lock()
		w.cancel = nil
		stale := w.closed || next.generation != w.generation
		w.mu.Unlock()
		if stale {
			continue
		}
		generation := next.generation
		w.deliver(func() {
			w.mu.Lock()
			stale := w.closed || generation != w.generation
			w.mu.Unlock()
			if stale {
				return
			}
			if err != nil {
				next.failed(err)
			} else {
				next.done(result)
			}
		})
	}
}

func safely(ctx context.Context, work func(ctx context.Context) (any, error)) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r}
		}
	}()
	return work(ctx)
}

// PanicError is a request that panicked (the worker must stay alive).
type PanicError struct{ Value any }

func (e *PanicError) Error() string { return "internal error in a request" }

// Wait blocks until the worker goroutine ended after Close (tests).
func (w *Worker) Wait() { <-w.finished }
