package catalog

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Precedences is the source order per kind and field the merger applies:
// the compiled defaults (precedence.go) with field_precedence's rows laid
// over them.
type Precedences map[taxonomy.MediaKind]map[Field][]string

// DefaultPrecedences is a copy of the compiled lists.
func DefaultPrecedences() Precedences {
	out := Precedences{}
	for kind, fields := range precedence {
		out[kind] = map[Field][]string{}
		for f, list := range fields {
			out[kind][f] = append([]string(nil), list...)
		}
	}
	return out
}

// For is the list for kind and field before stale sources are demoted; nil
// when the field is not merged for kind (or is FieldImage). A nil
// Precedences is the defaults.
func (p Precedences) For(kind taxonomy.MediaKind, f Field) []string {
	if p == nil {
		return Precedence(kind, f)
	}
	return p[kind][f]
}

// Get makes a fixed Precedences a PrecedenceSource.
func (p Precedences) Get(context.Context) (Precedences, error) { return p, nil }

func (p Precedences) order(kind taxonomy.MediaKind, f Field, stale map[string]bool) []string {
	return demote(p.For(kind, f), stale)
}

// PrecedenceSource hands the merger the lists to apply; an error when
// there are none it may use.
type PrecedenceSource interface {
	Get(ctx context.Context) (Precedences, error)
}

// ResolvePrecedences lays rows over the defaults. What it cannot use it
// ignores and describes in problems: a row for an unknown kind or for a
// field with no list for its kind (image has none), an unknown or repeated
// source (dropped from the list), and a row left with no source (the
// default list stays).
func ResolvePrecedences(rows []field_precedence.FieldPrecedence) (Precedences, []string) {
	out := DefaultPrecedences()
	var problems []string
	for _, row := range rows {
		kind := taxonomy.MediaKind(row.MediaKind)
		fields, ok := out[kind]
		if !ok {
			problems = append(problems, fmt.Sprintf("field_precedence %s/%s: unknown kind; row ignored", row.MediaKind, row.Field))
			continue
		}
		f := Field(row.Field)
		if _, ok := fields[f]; !ok {
			problems = append(problems, fmt.Sprintf("field_precedence %s/%s: not a field with a source list for %s; row ignored", row.MediaKind, row.Field, row.MediaKind))
			continue
		}
		known := map[string]bool{}
		for _, s := range knownSources[kind] {
			known[s] = true
		}
		seen := map[string]bool{}
		list := make([]string, 0, len(row.Sources))
		var dropped []string
		for _, s := range row.Sources {
			switch {
			case !known[s]:
				dropped = append(dropped, fmt.Sprintf("unknown source %q", s))
			case seen[s]:
				dropped = append(dropped, fmt.Sprintf("repeated source %q", s))
			default:
				seen[s] = true
				list = append(list, s)
			}
		}
		if len(dropped) > 0 {
			problems = append(problems, fmt.Sprintf("field_precedence %s/%s: %s ignored", row.MediaKind, row.Field, strings.Join(dropped, ", ")))
		}
		if len(list) == 0 {
			problems = append(problems, fmt.Sprintf("field_precedence %s/%s: no usable source; the default list applies", row.MediaKind, row.Field))
			continue
		}
		fields[f] = list
	}
	sort.Strings(problems)
	return out, problems
}

// PrecedenceStore reads field_precedence.
type PrecedenceStore interface {
	All(ctx context.Context) ([]field_precedence.FieldPrecedence, error)
}

const (
	// PrecedenceTTL is how long a PrecedenceCache keeps the lists before
	// reading field_precedence again: an admin's change reaches a running
	// sync or scrape within it.
	PrecedenceTTL = time.Minute
	// PrecedenceReadTimeout bounds one read of field_precedence.
	PrecedenceReadTimeout = 10 * time.Second
	// PrecedenceRetryBackoff is the wait before retrying a failed read:
	// once within a title when the lists were never read, and before the
	// next refresh after a failed one.
	PrecedenceRetryBackoff = 2 * time.Second
)

// PrecedenceCache is the PrecedenceSource over field_precedence.
//
// The lists are read on first use and again once TTL has passed, only by a
// title that reaches a merge and never inside its transaction (a read there
// needs a second pool connection while the title holds one): inside it the
// merger takes what Cached holds (Merger.withPrecedence). A refresh does not
// hold the cache while it reads: one caller reads (with its own timeout,
// not the caller's cancellation) and everyone else keeps the lists they
// had. A failed refresh keeps those lists and is retried after
// PrecedenceRetryBackoff.
//
// Until a read has succeeded there are no lists: Get retries once after the
// backoff and then fails, and the title fails with it, rather than merging
// by the compiled defaults and overwriting what an admin set. Titles until
// the backoff has passed fail at once; the next one after it reads again.
// Failed reads are warned about once per outage (until a read succeeds).
//
// It logs with no item in the context: a bad row is the admin's to fix, not
// a reason to mark whichever title happened to trigger the read partial.
// Each problem with the rows is logged once while it lasts (again if it
// comes back after a read without it).
type PrecedenceCache struct {
	Store PrecedenceStore
	Log   logger.Logger
	// TTL defaults to PrecedenceTTL.
	TTL time.Duration
	Now func() time.Time
	// Sleep waits d (tests replace it); nil sleeps, or returns early when
	// ctx ends.
	Sleep func(ctx context.Context, d time.Duration) error

	mu         sync.Mutex
	cur        Precedences
	loaded     time.Time // the last successful read
	retryAt    time.Time // no refresh before this, after a failed one
	refreshing bool
	lastErr    error // the last failed read's
	down       bool  // reads failing since the last success (warned once)
	warned     map[string]bool
	first      singleflight.Group
}

// NewPrecedenceCache is a PrecedenceCache over store.
func NewPrecedenceCache(store PrecedenceStore, log logger.Logger) *PrecedenceCache {
	return &PrecedenceCache{Store: store, Log: log}
}

func (c *PrecedenceCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *PrecedenceCache) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return PrecedenceTTL
}

func (c *PrecedenceCache) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *PrecedenceCache) Get(ctx context.Context) (Precedences, error) {
	c.mu.Lock()
	now := c.now()
	if c.cur != nil {
		cur := c.cur
		if now.Sub(c.loaded) < c.ttl() || c.refreshing || now.Before(c.retryAt) {
			c.mu.Unlock()
			return cur, nil
		}
		c.refreshing = true
		c.mu.Unlock()
		// This caller refreshes; the others keep cur meanwhile.
		_, err := c.read(ctx)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.refreshing = false
		if err != nil {
			c.failedLocked(err, "field_precedence unreadable, merging by the lists read before: %s")
		}
		return c.cur, nil
	}
	if now.Before(c.retryAt) {
		// The last first read failed: fail fast until the backoff passes.
		err := c.lastErr
		c.mu.Unlock()
		return nil, neverRead(err)
	}
	c.mu.Unlock()

	// Never read: one read at a time, shared by everyone waiting. The
	// wait between tries is the shared read's own, not the caller's that
	// happened to start it.
	v, err, _ := c.first.Do("first", func() (any, error) {
		p, err := c.read(ctx)
		if err == nil {
			return p, nil
		}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*PrecedenceRetryBackoff)
		defer cancel()
		if serr := c.sleep(wctx, PrecedenceRetryBackoff); serr != nil {
			return nil, err
		}
		return c.read(ctx)
	})
	if err != nil {
		c.mu.Lock()
		if c.cur == nil {
			c.failedLocked(err, "field_precedence unreadable and never read: not merging: %s")
		}
		c.mu.Unlock()
		return nil, neverRead(err)
	}
	return v.(Precedences), nil
}

func neverRead(err error) error {
	return fmt.Errorf("field precedence unreadable (never read, so not merging by the compiled defaults): %w", err)
}

// failedLocked records a failed read: no read again before the backoff, and
// one Warn per outage (until a read succeeds). c.mu is held.
func (c *PrecedenceCache) failedLocked(err error, format string) {
	c.retryAt = c.now().Add(PrecedenceRetryBackoff)
	c.lastErr = err
	if !c.down {
		c.down = true
		c.logWarn(fmt.Sprintf(format, err))
	}
}

// Cached is the lists as they are, without reading: nil before the first
// read. due says a read is wanted (never read, or the TTL has passed and no
// failed read is backing off).
func (c *PrecedenceCache) Cached() (p Precedences, due bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Before(c.retryAt) {
		return c.cur, c.cur == nil
	}
	return c.cur, c.cur == nil || now.Sub(c.loaded) >= c.ttl()
}

// read reads and resolves the rows, and on success stores them. It runs
// without the caller's cancellation (a shared read) but with its own
// timeout.
func (c *PrecedenceCache) read(ctx context.Context) (Precedences, error) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), PrecedenceReadTimeout)
	defer cancel()
	rows, err := c.Store.All(rctx)
	if err != nil {
		return nil, err
	}
	p, problems := ResolvePrecedences(rows)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur, c.loaded, c.retryAt, c.lastErr, c.down = p, c.now(), time.Time{}, nil, false
	// Warned is the problems of this read: one still there is not repeated,
	// one gone is forgotten (and warned again if it comes back).
	still := map[string]bool{}
	for _, msg := range problems {
		if !c.warned[msg] {
			c.logWarn(msg)
		}
		still[msg] = true
	}
	c.warned = still
	return p, nil
}

func (c *PrecedenceCache) logWarn(msg string) {
	if c.Log != nil {
		c.Log.Warn(context.Background(), "%s", msg)
	}
}
