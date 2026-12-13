package progress

import (
	"context"
	"strings"
	"sync"
)

// ItemScope is the item a piece of code is running on behalf of.
//
// The crawler puts one in the context of every task it runs, so a Queue call
// inside a handler knows its parent, and a log line written deep inside a
// handler is tagged with the item without threading an id through every call.
type ItemScope struct {
	ID      string
	Attempt int

	mu       sync.Mutex
	warnings []string
	label    string
}

// MaxWarnings is how many warning lines an attempt keeps; the rest are dropped.
const MaxWarnings = 20

type scopeKey struct{}

// WithScope returns ctx carrying scope.
func WithScope(ctx context.Context, scope *ItemScope) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope)
}

// ScopeFrom returns the item ctx runs for, or nil.
func ScopeFrom(ctx context.Context) *ItemScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(scopeKey{}).(*ItemScope)
	return scope
}

// NoteWarning records a warning line against the current item. Any warning
// makes the item's outcome "partial" rather than "ok".
func (s *ItemScope) NoteWarning(message string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.warnings) >= MaxWarnings {
		return
	}
	if len(message) > 300 {
		message = message[:297] + "..."
	}
	s.warnings = append(s.warnings, message)
}

// Warnings returns a copy of the warnings noted so far.
func (s *ItemScope) Warnings() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.warnings))
	copy(out, s.warnings)
	return out
}

// SetLabel gives the item a better label than its URL, once the page says
// what it is (e.g. the anime's title).
func (s *ItemScope) SetLabel(label string) {
	if s == nil {
		return
	}
	label = strings.TrimSpace(label)
	if label == "" {
		return
	}
	s.mu.Lock()
	s.label = label
	s.mu.Unlock()
}

// Label returns the label set by SetLabel, or "".
func (s *ItemScope) Label() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.label
}

// LabelCurrentItem labels the item ctx runs for. A no-op outside a task.
func LabelCurrentItem(ctx context.Context, label string) {
	ScopeFrom(ctx).SetLabel(label)
}

// ItemTag is the prefix a log line carries when it belongs to an item:
// "[item:anime:5114] ". The admin panel's log view keys on it.
func ItemTag(id string) string {
	if id == "" {
		return ""
	}
	return "[item:" + id + "] "
}
