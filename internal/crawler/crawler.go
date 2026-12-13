// Package crawler runs scrape tasks: the Go counterpart of puppeteer-cluster.
//
// A fixed number of workers take queued items in order. An item whose handler
// fails goes to the back of the queue, up to RetryLimit more times; a handler
// that runs past Timeout is given up on. Every item is reported through the
// tracker, so handlers only scrape and queue.
package crawler

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const (
	// DefaultRetryLimit is retries after the first attempt: an item gets
	// RetryLimit+1 attempts, each retry at the back of the queue.
	DefaultRetryLimit = 3
	// DefaultTimeout is how long one attempt may run.
	DefaultTimeout = 5 * time.Minute
)

// Handler scrapes one queued item.
type Handler interface {
	Handle(ctx context.Context, data progress.Data) error
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, data progress.Data) error

func (f HandlerFunc) Handle(ctx context.Context, data progress.Data) error { return f(ctx, data) }

// Router picks the handler for an item. Returning nil fails the item.
type Router interface {
	Route(kind progress.Kind, data progress.Data) Handler
}

// Queuer is what handlers use to queue follow-up pages. ctx is the handler's
// own, which is how the new item learns its parent.
type Queuer interface {
	Queue(ctx context.Context, data progress.Data)
}

// Tracker reports items; *progress.Tracker implements it.
type Tracker interface {
	Enqueue(ctx context.Context, d progress.Data) *progress.QueuedItem
	Start(ctx context.Context, q *progress.QueuedItem, worker int) (context.Context, *progress.ItemScope)
	Finish(q *progress.QueuedItem, scope *progress.ItemScope)
	Fail(q *progress.QueuedItem, err error, willRetry bool)
}

// Options size the crawler.
type Options struct {
	Concurrency int
	// RetryLimit is retries after the first attempt: 0 means
	// DefaultRetryLimit, a negative value none.
	RetryLimit int
	Timeout    time.Duration
}

type job struct {
	item  *progress.QueuedItem
	tries int
}

// Crawler is a worker pool over a FIFO queue.
type Crawler struct {
	router  Router
	tracker Tracker
	opts    Options

	mu      sync.Mutex
	cond    *sync.Cond
	queue   []*job
	busy    int
	closed  bool
	started bool
	wg      sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

func New(router Router, tracker Tracker, opts Options) *Crawler {
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	switch {
	case opts.RetryLimit == 0:
		opts.RetryLimit = DefaultRetryLimit
	case opts.RetryLimit < 0:
		opts.RetryLimit = 0
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	c := &Crawler{router: router, tracker: tracker, opts: opts}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// MaxAttempts is RetryLimit + 1.
func (c *Crawler) MaxAttempts() int { return c.opts.RetryLimit + 1 }

// Start launches the workers. Items queued before Start wait for it.
func (c *Crawler) Start(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return
	}
	c.started = true
	c.ctx, c.cancel = context.WithCancel(ctx)
	for w := 0; w < c.opts.Concurrency; w++ {
		c.wg.Add(1)
		go c.worker(w)
	}
}

// Queue adds a page. The tracker may decline it (a voice actor already queued
// in this run), in which case nothing happens.
func (c *Crawler) Queue(ctx context.Context, data progress.Data) {
	item := c.tracker.Enqueue(ctx, data)
	if item == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.queue = append(c.queue, &job{item: item})
	c.cond.Signal()
}

// Idle blocks until the queue is empty and no worker is busy. Handlers queue
// follow-ups before they return, so idle means the run is done.
func (c *Crawler) Idle() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.queue) > 0 || c.busy > 0 {
		c.cond.Wait()
	}
}

// Close stops the workers once they finish their current item.
func (c *Crawler) Close() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	cancel := c.cancel
	c.mu.Unlock()
	c.wg.Wait()
	if cancel != nil {
		cancel()
	}
}

func (c *Crawler) worker(id int) {
	defer c.wg.Done()
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && !c.closed {
			c.cond.Wait()
		}
		if c.closed && len(c.queue) == 0 {
			c.mu.Unlock()
			return
		}
		j := c.queue[0]
		c.queue[0] = nil
		c.queue = c.queue[1:]
		c.busy++
		c.mu.Unlock()

		err := c.run(id, j)

		c.mu.Lock()
		if err != nil {
			willRetry := j.tries < c.opts.RetryLimit && !c.closed && !permanent(err)
			c.tracker.Fail(j.item, err, willRetry)
			if willRetry {
				j.tries++
				c.queue = append(c.queue, j)
			}
		}
		c.busy--
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

// run is one attempt. A handler that overruns the timeout is abandoned: its
// context is cancelled and the attempt reported failed, and if it does finish
// later the tracker ignores it.
func (c *Crawler) run(worker int, j *job) error {
	handler := c.router.Route(j.item.Kind, j.item.Data)
	if handler == nil {
		return Permanent(fmt.Errorf("no handler for %s", j.item))
	}

	ctx, cancel := context.WithTimeout(c.ctx, c.opts.Timeout)
	defer cancel()
	taskCtx, scope := c.tracker.Start(ctx, j.item, worker)

	done := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("panic: %v\n%s", r, debug.Stack())
			}
		}()
		done <- handler.Handle(taskCtx, j.item.Data.Clone())
	}()

	select {
	case err := <-done:
		if err != nil {
			return err
		}
		c.tracker.Finish(j.item, scope)
		return nil
	case <-ctx.Done():
		if c.ctx.Err() != nil {
			return c.ctx.Err()
		}
		return fmt.Errorf("Timeout hit: %d", c.opts.Timeout.Milliseconds())
	}
}

type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// Permanent marks an error that retrying cannot fix (a 404, an item with no
// handler): the item fails without going back on the queue.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

func permanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}
