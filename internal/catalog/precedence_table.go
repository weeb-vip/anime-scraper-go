package catalog

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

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
func (p Precedences) Get(context.Context) Precedences { return p }

func (p Precedences) order(kind taxonomy.MediaKind, f Field, stale map[string]bool) []string {
	return demote(p.For(kind, f), stale)
}

// PrecedenceSource hands the merger the lists to apply.
type PrecedenceSource interface {
	Get(ctx context.Context) Precedences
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

// PrecedenceTTL is how long a PrecedenceCache keeps the lists before reading
// field_precedence again: an admin's change reaches a running sync or
// scrape within it.
const PrecedenceTTL = time.Minute

// PrecedenceCache is the PrecedenceSource over field_precedence: read on
// first use and again once TTL has passed. When the read fails it keeps
// what it had (the defaults before any read succeeded) and tries again after
// TTL.
//
// It logs with no item in the context: a bad row is the admin's to fix, not
// a reason to mark whichever title happened to trigger the read partial.
// Each problem with the rows is logged once per process.
type PrecedenceCache struct {
	Store PrecedenceStore
	Log   logger.Logger
	// TTL defaults to PrecedenceTTL.
	TTL time.Duration
	Now func() time.Time

	mu     sync.Mutex
	cur    Precedences
	loaded time.Time
	warned map[string]bool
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

func (c *PrecedenceCache) Get(ctx context.Context) Precedences {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.cur != nil && now.Sub(c.loaded) < c.ttl() {
		return c.cur
	}
	// Set before the read, so a failing read is retried once per TTL rather
	// than once per title.
	c.loaded = now
	rows, err := c.Store.All(ctx)
	if err != nil {
		if c.cur == nil {
			c.cur = DefaultPrecedences()
		}
		c.warn(fmt.Sprintf("field_precedence unreadable, merging by the lists read before (or the defaults): %s", err), false)
		return c.cur
	}
	p, problems := ResolvePrecedences(rows)
	for _, msg := range problems {
		c.warn(msg, true)
	}
	c.cur = p
	return p
}

// warn logs msg without an item; once only when once is set.
func (c *PrecedenceCache) warn(msg string, once bool) {
	if c.Log == nil {
		return
	}
	if once {
		if c.warned[msg] {
			return
		}
		if c.warned == nil {
			c.warned = map[string]bool{}
		}
		c.warned[msg] = true
	}
	c.Log.Warn(context.Background(), "%s", msg)
}
