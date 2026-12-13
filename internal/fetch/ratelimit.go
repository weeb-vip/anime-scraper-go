package fetch

import (
	"context"
	"net/url"
	"sync"

	"golang.org/x/time/rate"
)

// RateLimited wraps a Fetcher so page loads to any one host stay under a
// rate, across every worker. A decorator, so either fetcher can have it.
type RateLimited struct {
	next  Fetcher
	rps   float64
	mu    sync.Mutex
	hosts map[string]*rate.Limiter
}

// NewRateLimited caps loads per host at rps. rps <= 0 returns next unchanged.
func NewRateLimited(next Fetcher, rps float64) Fetcher {
	if rps <= 0 {
		return next
	}
	return &RateLimited{next: next, rps: rps, hosts: map[string]*rate.Limiter{}}
}

func (r *RateLimited) limiter(rawURL string) *rate.Limiter {
	host := rawURL
	if u, err := url.Parse(rawURL); err == nil {
		host = u.Host
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.hosts[host]
	if l == nil {
		l = rate.NewLimiter(rate.Limit(r.rps), 1)
		r.hosts[host] = l
	}
	return l
}

func (r *RateLimited) Fetch(ctx context.Context, rawURL string, opts Options) (*Page, error) {
	if err := r.limiter(rawURL).Wait(ctx); err != nil {
		return nil, err
	}
	return r.next.Fetch(ctx, rawURL, opts)
}

func (r *RateLimited) Close() error { return r.next.Close() }
