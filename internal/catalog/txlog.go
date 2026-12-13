package catalog

import (
	"context"
	"sync"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// txLog holds back the lines a title's transaction writes until it ends:
// a line saying a write happened is only true once it committed. Each line
// keeps its context, so replayed it is tagged with its item and a Warn
// still makes that item partial.
type txLog struct {
	mu    sync.Mutex
	lines []txLine
}

type txLine struct {
	to     logger.Logger
	level  logger.Level
	ctx    context.Context
	format string
	args   []any
}

// logger is a Logger writing to b, then to to.
func (b *txLog) logger(to logger.Logger) logger.Logger { return &txLogger{buf: b, to: to} }

func (b *txLog) add(l txLine) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, l)
}

// committed writes every line held back.
func (b *txLog) committed() { b.replay(logger.LevelDebug) }

// rolledBack writes only the Warn and Error lines: what the Info and Debug
// ones said was done was undone.
func (b *txLog) rolledBack() { b.replay(logger.LevelWarn) }

func (b *txLog) replay(min logger.Level) {
	b.mu.Lock()
	lines := b.lines
	b.lines = nil
	b.mu.Unlock()
	for _, l := range lines {
		if l.level < min {
			continue
		}
		switch l.level {
		case logger.LevelDebug:
			l.to.Debug(l.ctx, l.format, l.args...)
		case logger.LevelInfo:
			l.to.Info(l.ctx, l.format, l.args...)
		case logger.LevelWarn:
			l.to.Warn(l.ctx, l.format, l.args...)
		default:
			l.to.Error(l.ctx, l.format, l.args...)
		}
	}
}

type txLogger struct {
	buf *txLog
	to  logger.Logger
}

func (l *txLogger) Named(service string) logger.Logger {
	return &txLogger{buf: l.buf, to: l.to.Named(service)}
}

func (l *txLogger) Debug(ctx context.Context, format string, args ...any) {
	l.buf.add(txLine{l.to, logger.LevelDebug, ctx, format, args})
}

func (l *txLogger) Info(ctx context.Context, format string, args ...any) {
	l.buf.add(txLine{l.to, logger.LevelInfo, ctx, format, args})
}

func (l *txLogger) Warn(ctx context.Context, format string, args ...any) {
	l.buf.add(txLine{l.to, logger.LevelWarn, ctx, format, args})
}

func (l *txLogger) Error(ctx context.Context, format string, args ...any) {
	l.buf.add(txLine{l.to, logger.LevelError, ctx, format, args})
}

// Item lines are not about the transaction's writes: written at once.
func (l *txLogger) Item(level logger.Level, itemID, message string) {
	l.to.Item(level, itemID, message)
}
