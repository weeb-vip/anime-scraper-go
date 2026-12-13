package catalog

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// ErrStopRun is wrapped by a source's error when the run must stop (the
// source keeps refusing us). Any other error fails only the one title.
var ErrStopRun = errors.New("source refuses requests; stopping the run")

// MovedError is a source answering for an id with another id's title (a
// merged MangaUpdates series): Fetched is that answer. A match-only sync
// moves the id's external_id row to the new id when it can.
type MovedError struct {
	From    Ref
	Fetched Fetched
}

func (e *MovedError) Error() string {
	return fmt.Sprintf("%s now answers as %s (merged)", refString(e.From), refString(e.Fetched.Record.Ref))
}

// ErrGone is a source saying an id no longer exists (a 404 for a series
// it used to have). A match-only sync retires the id's external_id row.
var ErrGone = errors.New("the source no longer has this id")

// BatchFetcher is a Source that fetches many ids per request.
type BatchFetcher interface {
	// FetchBatch fetches ids of one kind; ids the source does not know are
	// missing from the answer.
	FetchBatch(ctx context.Context, kind taxonomy.MediaKind, ids []string) ([]Fetched, error)
}

// RecordDiscoverer is a Source whose discovery answers carry the full
// records, so nothing has to be fetched again. fn is called per title, in
// the source's order; an error from fn stops the walk.
type RecordDiscoverer interface {
	DiscoverRecords(ctx context.Context, q DiscoverQuery, fn func(Fetched) error) error
}

// PayloadFetcher is a Source that returns the raw payload with a record.
type PayloadFetcher interface {
	FetchPayload(ctx context.Context, ref Ref) (Fetched, error)
}

// MatchOnly is a Source whose records only update titles we already have:
// a record that matches none of ours is skipped (counted as unmatched), never
// created. For sources that are not a catalog of their own (MangaUpdates)
// or that list far more than we carry (MangaDex).
type MatchOnly interface {
	MatchOnly() bool
}

// Registry is the sources by name.
type Registry struct {
	sources map[string]Source
}

func NewRegistry(sources ...Source) *Registry {
	r := &Registry{sources: map[string]Source{}}
	for _, s := range sources {
		r.Register(s)
	}
	return r
}

// Register adds a source, replacing one with the same name.
func (r *Registry) Register(s Source) {
	r.sources[s.Name()] = s
}

// Get is the source called name.
func (r *Registry) Get(name string) (Source, error) {
	s, ok := r.sources[name]
	if !ok {
		return nil, fmt.Errorf("unknown source %q (have %v)", name, r.Names())
	}
	return s, nil
}

func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.sources))
	for n := range r.sources {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
