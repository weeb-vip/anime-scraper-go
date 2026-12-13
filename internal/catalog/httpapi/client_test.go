package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

type fakeClock struct {
	mu    sync.Mutex
	t     time.Time
	slept []time.Duration
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slept = append(c.slept, d)
	c.t = c.t.Add(d)
	return nil
}

func newTest(t *testing.T, h http.HandlerFunc) (*Client, *fakeClock) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New("Test", srv.URL, 60, logger.New(logger.LevelError, io.Discard))
	c.Unlimited()
	clock := &fakeClock{t: time.Unix(1797177600, 0)}
	c.SetClock(clock.now, clock.sleep)
	return c, clock
}

func TestGetSendsUserAgentAndQuery(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, UserAgent, r.Header.Get("User-Agent"))
		assert.Equal(t, "/v1/x", r.URL.Path)
		assert.Equal(t, "2", r.URL.Query().Get("a"))
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	b, err := c.Get(context.Background(), "/v1/x", map[string][]string{"a": {"2"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(b))
}

func TestPostSendsJSON(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		b, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"q":1}`, string(b))
		_, _ = w.Write([]byte(`{}`))
	})
	_, err := c.Post(context.Background(), "/s", map[string]int{"q": 1})
	require.NoError(t, err)
}

func TestNotFound(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, err := c.Get(context.Background(), "/v1/series/1", nil)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.NotErrorIs(t, err, catalog.ErrStopRun)
}

func TestRefusalPausesThenSucceeds(t *testing.T) {
	n := 0
	c, clock := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if n == 2 {
			// MangaDex style: the end of the window as a unix time.
			w.Header().Set("X-RateLimit-Retry-After", strconv.FormatInt(time.Unix(1797177600, 0).Add(10*time.Minute).Unix(), 10))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	_, err := c.Get(context.Background(), "/", nil)
	require.NoError(t, err)
	require.Len(t, clock.slept, 2)
	assert.Equal(t, time.Minute, clock.slept[0], "at least RefusalBackoff")
	assert.Equal(t, 10*time.Minute-time.Minute, clock.slept[1], "until the window ends")
}

func TestRepeatedRefusalsStopTheRun(t *testing.T) {
	n := 0
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(http.StatusForbidden)
	})
	c.MaxRefusals = 3
	_, err := c.Get(context.Background(), "/", nil)
	assert.ErrorIs(t, err, catalog.ErrStopRun)
	assert.Equal(t, 4, n)
	// Later calls do not ask again.
	_, err = c.Get(context.Background(), "/", nil)
	assert.ErrorIs(t, err, catalog.ErrStopRun)
	assert.Equal(t, 4, n)
}

func TestServerErrorsRetryThenCountAsRefusal(t *testing.T) {
	n := 0
	c, clock := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("<html>Down for maintenance</html>"))
	})
	c.MaxServerErrors = 2
	c.MaxRefusals = 1
	_, err := c.Get(context.Background(), "/", nil)
	require.Error(t, err)
	assert.False(t, errors.Is(err, catalog.ErrStopRun), "the first failed request is one refusal")
	assert.Equal(t, 3, n)
	assert.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second}, clock.slept)

	_, err = c.Get(context.Background(), "/", nil)
	assert.ErrorIs(t, err, catalog.ErrStopRun, "the second in a row stops the run")
}

func TestOtherStatusIsAnError(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"bad"}`))
	})
	_, err := c.Get(context.Background(), "/", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 400")
	assert.Contains(t, err.Error(), "bad")
}
