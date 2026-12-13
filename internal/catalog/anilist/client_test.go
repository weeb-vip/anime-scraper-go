package anilist

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// fakeClock is the client's clock: sleeping advances it.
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

func newTestClient(t *testing.T, url string) (*Client, *fakeClock) {
	t.Helper()
	c := NewClient(60, logger.New(logger.LevelError, io.Discard))
	c.Endpoint = url
	c.limiter = rate.NewLimiter(rate.Inf, 1)
	clock := &fakeClock{t: time.Unix(1797177600, 0)}
	c.now, c.sleep = clock.now, clock.sleep
	return c, clock
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return b
}

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// fixtureServer answers like AniList from the recorded responses.
func fixtureServer(t *testing.T) (*httptest.Server, *[]gqlRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []gqlRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var req gqlRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		w.Header().Set("X-RateLimit-Limit", "90")
		w.Header().Set("X-RateLimit-Remaining", "80")
		switch {
		case strings.Contains(req.Query, "Media(id:"):
			switch req.Variables["id"] {
			case 5114.0:
				_, _ = w.Write(fixture(t, "media_5114_anime.json"))
			case 30002.0:
				_, _ = w.Write(fixture(t, "media_30002_manga.json"))
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"errors":[{"message":"Not Found.","status":404}],"data":{"Media":null}}`))
			}
		case strings.Contains(req.Query, "id_in"):
			_, _ = w.Write(fixture(t, "by_ids_5114_21.json"))
		case strings.Contains(req.Query, "seasonYear: $seasonYear"):
			if req.Variables["page"] == 1.0 {
				_, _ = w.Write(fixture(t, "season_winter_2027_p1.json"))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"Page":{"pageInfo":{"hasNextPage":false},"media":[]}}}`))
		case strings.Contains(req.Query, "UPDATED_AT_DESC"):
			_, _ = w.Write(fixture(t, "updated_p1.json"))
		default:
			t.Errorf("unexpected query %s", req.Query)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// scripted answers each request with the next status/header pair, then 200.
func scripted(t *testing.T, script []func(w http.ResponseWriter)) (*httptest.Server, *int) {
	t.Helper()
	n := 0
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		i := n
		n++
		mu.Unlock()
		if i < len(script) {
			script[i](w)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"Media":{"id":1}}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func status(code int, headers ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"Too Many Requests.","status":429}]}`))
	}
}

func TestQueryHonoursRetryAfter(t *testing.T) {
	srv, n := scripted(t, []func(http.ResponseWriter){status(429, "Retry-After", "30")})
	c, clock := newTestClient(t, srv.URL)
	data, err := c.Query(context.Background(), queryMedia, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"Media":{"id":1}}`, string(data))
	assert.Equal(t, 2, *n)
	// Retry-After 30s, but a first refusal pauses at least RefusalBackoff.
	assert.Equal(t, []time.Duration{time.Minute}, clock.slept)
}

func TestQueryRefusalsDoubleThenStopTheRun(t *testing.T) {
	var script []func(http.ResponseWriter)
	for i := 0; i < 10; i++ {
		script = append(script, status(429, "Retry-After", "1"))
	}
	srv, n := scripted(t, script)
	c, clock := newTestClient(t, srv.URL)
	_, err := c.Query(context.Background(), queryMedia, nil)
	assert.ErrorIs(t, err, catalog.ErrStopRun)
	assert.Equal(t, 6, *n, "MaxRefusals pauses, then the sixth refusal stops")
	assert.Equal(t, []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute}, clock.slept)

	// Every later query fails at once.
	_, err = c.Query(context.Background(), queryMedia, nil)
	assert.ErrorIs(t, err, catalog.ErrStopRun)
	assert.Equal(t, 6, *n)
}

func TestQuerySuccessResetsRefusals(t *testing.T) {
	srv, _ := scripted(t, []func(http.ResponseWriter){status(429), status(429)})
	c, _ := newTestClient(t, srv.URL)
	_, err := c.Query(context.Background(), queryMedia, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, c.refusals)
}

func TestQueryBacksOffOnServerErrors(t *testing.T) {
	srv, n := scripted(t, []func(http.ResponseWriter){status(502), status(503)})
	c, clock := newTestClient(t, srv.URL)
	_, err := c.Query(context.Background(), queryMedia, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, *n)
	assert.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second}, clock.slept)
}

func TestQueryGivesUpAfterServerErrors(t *testing.T) {
	srv, n := scripted(t, []func(http.ResponseWriter){status(500), status(500), status(500), status(500), status(500)})
	c, _ := newTestClient(t, srv.URL)
	_, err := c.Query(context.Background(), queryMedia, nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, catalog.ErrStopRun, "one title fails, the run goes on")
	assert.Equal(t, 5, *n)
}

func TestQueryPausesWhenBudgetRunsOut(t *testing.T) {
	reset := time.Unix(1797177600, 0).Add(40 * time.Second).Unix()
	srv, _ := scripted(t, []func(http.ResponseWriter){func(w http.ResponseWriter) {
		w.Header().Set("X-RateLimit-Limit", "30")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", itoa(reset))
		_, _ = w.Write([]byte(`{"data":{"Media":{"id":1}}}`))
	}})
	c, clock := newTestClient(t, srv.URL)
	c.limiter = rate.NewLimiter(perMinuteLimit(60), 1)
	_, err := c.Query(context.Background(), queryMedia, nil)
	require.NoError(t, err)
	assert.Equal(t, perMinuteLimit(25), c.limiter.Limit(), "slowed to 5/6 of AniList's limit")
	assert.Empty(t, clock.slept)

	c.limiter = rate.NewLimiter(rate.Inf, 1) // the limiter's own wait is real time
	_, err = c.Query(context.Background(), queryMedia, nil)
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{40 * time.Second}, clock.slept, "waited for the reset")
}

func TestQueryNotFoundAndGraphQLErrors(t *testing.T) {
	srv, _ := scripted(t, []func(http.ResponseWriter){
		status(404),
		status(400),
		func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"Validation error"}]}`))
		},
	})
	c, _ := newTestClient(t, srv.URL)
	_, err := c.Query(context.Background(), queryMedia, nil)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = c.Query(context.Background(), queryMedia, nil)
	assert.ErrorContains(t, err, "HTTP 400")
	_, err = c.Query(context.Background(), queryMedia, nil)
	assert.ErrorContains(t, err, "Validation error")
}

func TestNewClientCapsRate(t *testing.T) {
	assert.Equal(t, DefaultPerMinute, NewClient(0, nil).PerMinute())
	assert.Equal(t, MaxPerMinute, NewClient(500, nil).PerMinute())
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
