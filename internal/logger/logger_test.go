package logger

import (
	"bytes"
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

// The admin panel's parser, copied from admin-panel src/views/scrapes/run/logLines.ts.
var adminPanelLine = regexp.MustCompile(`^\[Scraper\] - (?:\d{2}-\d{2}-\d{2} )?(\d{2}:\d{2}:\d{2})\s+(ERROR|WARN|INFO|DEBUG|VERBOSE)\s+(?:\[([^\]]+)\]\s*)?(?:\[item:([^\]]+)\]\s*)?([\s\S]*)$`)

func TestLinesMatchTheAdminPanelParser(t *testing.T) {
	var buf bytes.Buffer
	l := NewWithClock(LevelDebug, &buf, func() time.Time { return time.Date(2027, 1, 4, 14, 2, 7, 0, time.UTC) }).Named("MyAnimeListService")
	scope := &progress.ItemScope{ID: "anime:61003", Attempt: 1}
	ctx := progress.WithScope(context.Background(), scope)

	l.Warn(ctx, "Page load timed out after %dms", 15000)

	line := buf.String()
	assert.Equal(t, "[Scraper] - 27-01-04 14:02:07\tWARN [MyAnimeListService] [item:anime:61003] Page load timed out after 15000ms\n", line)
	m := adminPanelLine.FindStringSubmatch(line[:len(line)-1])
	if assert.NotNil(t, m) {
		assert.Equal(t, "WARN", m[2])
		assert.Equal(t, "anime:61003", m[4])
	}
	assert.Equal(t, []string{"Page load timed out after 15000ms"}, scope.Warnings(), "a warning during a task makes it partial")
}

func TestItemLinesDoNotCountAsWarnings(t *testing.T) {
	var buf bytes.Buffer
	l := New(LevelInfo, &buf)
	l.Item(LevelWarn, "anime:1", "Attempt 1 of 4 failed")
	l.Debug(context.Background(), "hidden below info")
	assert.Contains(t, buf.String(), "[item:anime:1] Attempt 1 of 4 failed")
	assert.NotContains(t, buf.String(), "hidden")
}
