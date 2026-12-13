// Package logger writes the scraper's log lines.
//
// The format is the Node scraper's, because the admin panel's run log parses
// it (admin-panel src/views/scrapes/run/logLines.ts):
//
//	[Scraper] - 26-12-13 14:02:07	WARN [MyAnimeListService] [item:anime:61003] Page load timed out
//
// A line written while a task runs is tagged with that task's item, read from
// the context; a warning logged that way also counts against the item, which
// makes its outcome "partial" rather than "ok".
package logger

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func ParseLevel(s string) Level {
	switch strings.ToLower(s) {
	case "info":
		return LevelInfo
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	}
	return LevelDebug
}

func (l Level) String() string {
	switch l {
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	}
	return "DEBUG"
}

// Logger is what every component logs through.
type Logger interface {
	Debug(ctx context.Context, format string, args ...any)
	Info(ctx context.Context, format string, args ...any)
	Warn(ctx context.Context, format string, args ...any)
	Error(ctx context.Context, format string, args ...any)
	// Item logs a line about a specific item without counting it as one of
	// that item's warnings (the tracker's own lines).
	Item(level Level, itemID, message string)
	// Named returns a logger whose lines carry service in brackets.
	Named(service string) Logger
}

type writer struct {
	mu    sync.Mutex
	out   io.Writer
	errw  io.Writer
	level Level
	now   func() time.Time
	color bool
}

type logger struct {
	w       *writer
	service string
}

// New builds a logger writing to stdout (and errors also to stderr's file
// counterpart is not kept: the pod log is the record).
func New(level Level, out io.Writer) Logger {
	if out == nil {
		out = os.Stdout
	}
	return &logger{w: &writer{out: out, level: level, now: time.Now}, service: "ScraperCommandModule"}
}

// NewWithClock is New with a fixed clock, for tests.
func NewWithClock(level Level, out io.Writer, now func() time.Time) Logger {
	return &logger{w: &writer{out: out, level: level, now: now}, service: "ScraperCommandModule"}
}

func (l *logger) Named(service string) Logger {
	return &logger{w: l.w, service: service}
}

func (l *logger) Debug(ctx context.Context, format string, args ...any) {
	l.log(ctx, LevelDebug, format, args...)
}
func (l *logger) Info(ctx context.Context, format string, args ...any) {
	l.log(ctx, LevelInfo, format, args...)
}
func (l *logger) Warn(ctx context.Context, format string, args ...any) {
	l.log(ctx, LevelWarn, format, args...)
}
func (l *logger) Error(ctx context.Context, format string, args ...any) {
	l.log(ctx, LevelError, format, args...)
}

func (l *logger) log(ctx context.Context, level Level, format string, args ...any) {
	message := format
	if len(args) > 0 {
		message = fmt.Sprintf(format, args...)
	}
	scope := progress.ScopeFrom(ctx)
	itemID := ""
	if scope != nil {
		itemID = scope.ID
		// A warning while a task runs makes that item partial.
		if level == LevelWarn {
			scope.NoteWarning(message)
		}
	}
	l.write(level, itemID, message)
}

func (l *logger) Item(level Level, itemID, message string) {
	l.write(level, itemID, message)
}

func (l *logger) write(level Level, itemID, message string) {
	if level < l.w.level {
		return
	}
	line := fmt.Sprintf("[Scraper] - %s\t%s [%s] %s%s\n",
		l.w.now().Format("06-01-02 15:04:05"), level, l.service, progress.ItemTag(itemID), message)
	l.w.mu.Lock()
	defer l.w.mu.Unlock()
	_, _ = io.WriteString(l.w.out, line)
}

// TrackerLog adapts a Logger to the tracker's LogFunc.
func TrackerLog(l Logger) progress.LogFunc {
	return func(level, message, itemID string) {
		l.Item(ParseLevel(level), itemID, message)
	}
}

// SinkLog adapts a Logger to the progress sink's log.
func SinkLog(l Logger) progress.SinkLog {
	return func(level, message string) {
		l.Item(ParseLevel(level), "", message)
	}
}
