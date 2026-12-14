//go:build integration

package scraper_test

// End to end: the real crawler, handlers, services and repositories, writing
// to Postgres in Docker, with MAL served from the parsers' saved pages.
//
//	GOWORK=off go test -tags integration ./internal/scraper/

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/config"
	migrations "github.com/weeb-vip/anime-scraper-go/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
)

var database *db.DB

func TestMain(m *testing.M) {
	os.Exit(func() int {
		name := fmt.Sprintf("anime-scraper-go-e2e-%d", time.Now().UnixNano())
		out, err := exec.Command("docker", "run", "--rm", "-d", "--name", name,
			"-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=pw", "-e", "POSTGRES_DB=anime", "postgres:16").CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "starting postgres: %v\n%s", err, out)
			return 1
		}
		defer exec.Command("docker", "rm", "-f", name).Run()
		out, err = exec.Command("docker", "port", name, "5432/tcp").Output()
		if err != nil {
			return 1
		}
		first := strings.Split(strings.TrimSpace(string(out)), "\n")[0]
		port, _ := strconv.Atoi(first[strings.LastIndex(first, ":")+1:])
		cfg := config.DBConfig{Host: "127.0.0.1", Port: uint(port), User: "postgres", Password: "pw",
			DataBase: "anime", SSLMode: "disable", MigrationsTable: "anime_scraper_go_migrations"}
		deadline := time.Now().Add(60 * time.Second)
		for {
			if err = migrations.MigrateUpWith(cfg); err == nil {
				break
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(os.Stderr, "migrating: %v\n", err)
				return 1
			}
			time.Sleep(time.Second)
		}
		if database, err = db.NewDatabase(cfg); err != nil {
			return 1
		}
		defer database.Close()
		return m.Run()
	}())
}

// fixtureFetcher serves MAL URLs from the parsers' testdata.
type fixtureFetcher struct {
	mu   sync.Mutex
	hits map[string]int
}

var fixtureRoutes = []struct {
	re   *regexp.Regexp
	file string
}{
	{regexp.MustCompile(`/anime/season/`), "season-2025-summer.html"},
	{regexp.MustCompile(`/anime/\d+.*/characters$`), "cast_5114_fmab.html"},
	{regexp.MustCompile(`/anime/\d+.*/episode`), "episodes_21_one_piece.html"},
	{regexp.MustCompile(`/anime/\d+`), "anime-5114-fmab.html"},
	{regexp.MustCompile(`/character/\d+`), "character_11_edward_elric.html"},
	{regexp.MustCompile(`/people/\d+`), "person_118_hiroshi_kamiya.html"},
	{regexp.MustCompile(`/manga/\d+.*/characters$`), "hellsing-characters.html"},
	{regexp.MustCompile(`/manga/\d+`), "manga-267-hellsing.html"},
	{regexp.MustCompile(`/topanime\.php`), "topanime-limit-50.html"},
	{regexp.MustCompile(`/anime\.php`), "anime-newly-added.html"},
}

func (f *fixtureFetcher) Fetch(_ context.Context, url string, _ fetch.Options) (*fetch.Page, error) {
	for _, r := range fixtureRoutes {
		if r.re.MatchString(url) {
			raw, err := os.ReadFile(filepath.Join("..", "sources", "myanimelist", "parse", "testdata", r.file))
			if err != nil {
				return nil, err
			}
			doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
			if err != nil {
				return nil, err
			}
			f.mu.Lock()
			f.hits[r.file]++
			f.mu.Unlock()
			return &fetch.Page{URL: url, Doc: doc, Status: 200}, nil
		}
	}
	return nil, fmt.Errorf("%w: no fixture for %s", fetch.ErrNotFound, url)
}
func (f *fixtureFetcher) Close() error { return nil }

type memSink struct {
	mu     sync.Mutex
	events []map[string]any
}

func (m *memSink) Publish(e progress.Event) {
	raw, _ := json.Marshal(e)
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	m.mu.Lock()
	m.events = append(m.events, obj)
	m.mu.Unlock()
}
func (m *memSink) Flush() {}

func newService(t *testing.T) (scraper.ScraperServiceImpl, *memSink, *fixtureFetcher, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	log := logger.New(logger.LevelDebug, &logs)
	linkService := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	animeService := anime.NewAnimeService(
		animerepo.NewAnimeRepository(database),
		anime_episode.NewAnimeEpisodeRepository(database),
		anime_character.NewAnimeCharacterRepository(database),
		anime_staff.NewAnimeStaffRepository(database),
		anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(database),
		anime_season.NewAnimeSeasonRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database),
		anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(database),
		external_id.NewExternalIDRepository(database),
		anime.TxOn(database),
	)
	workService := work.NewWorkService(workrepo.NewWorkRepository(database), work_character_link.NewWorkCharacterLinkRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database), external_id.NewExternalIDRepository(database))
	records := scrape_record.NewScrapeRecordService(filepath.Join(t.TempDir(), "scrape_record.txt"))

	fetcher := &fixtureFetcher{hits: map[string]int{}}
	sink := &memSink{}
	runs := scraper.NewRunFactory(config.ProgressConfig{Run: "e2e"}, scraper.Services{
		Anime: animeService, Works: workService, Links: linkService, Records: records,
	}, func(scraper.RunOptions) (fetch.Fetcher, error) { return fetcher, nil }, log)
	runs.NewSink = func() progress.Sink { return sink }
	return scraper.NewScraperService(runs, linkService, records, log), sink, fetcher, &logs
}

func count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, database.DB.Raw(sql, args...).Scan(&n).Error)
	return n
}

// checkEvents asserts the stream scraper-api folds is well formed.
func checkEvents(t *testing.T, events []map[string]any) {
	t.Helper()
	require.NotEmpty(t, events)
	assert.Equal(t, "run.started", events[0]["ev"])
	assert.Equal(t, "run.summary", events[len(events)-1]["ev"])
	queued := map[string]bool{}
	closed := map[string]bool{}
	prev := int64(0)
	for _, e := range events {
		seq := int64(e["seq"].(float64))
		assert.Greater(t, seq, prev, "seq is strictly increasing")
		prev = seq
		assert.Equal(t, "e2e", e["run"])
		id, _ := e["id"].(string)
		switch e["ev"] {
		case "item.queued":
			assert.False(t, queued[id], "ids are unique: %s", id)
			queued[id] = true
			if p, ok := e["parent"].(string); ok {
				assert.True(t, queued[p], "parent %s queued before child %s", p, id)
			}
		case "item.finished":
			closed[id] = true
		case "item.failed":
			if e["willRetry"] == false {
				closed[id] = true
			}
		}
	}
	for id := range queued {
		assert.True(t, closed[id], "every item ends: %s", id)
	}
}

func TestItemsRunScrapesAnAnimeAndEverythingItLeadsTo(t *testing.T) {
	svc, sink, fetcher, logs := newService(t)
	spec, err := scraper.ParseItemSpec("https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood")
	require.NoError(t, err)

	require.NoError(t, svc.ScrapeItems(context.Background(), scraper.RunOptions{Concurrency: 4}, []scraper.ItemSpec{spec}))

	assert.EqualValues(t, 1, count(t, `SELECT count(*) FROM anime WHERE mal_id = 5114 AND title_en IS NOT NULL`))
	assert.EqualValues(t, 1, count(t, `SELECT count(*) FROM myanimelist_link WHERE link = ? AND record_id IS NOT NULL`,
		"https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood"))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_character`))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_character_anime_link`))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_staff`))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_character_staff_link`))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_episodes`))
	assert.Positive(t, fetcher.hits["person_118_hiroshi_kamiya.html"], "voice actors were followed")

	checkEvents(t, sink.events)
	summary := sink.events[len(sink.events)-1]
	assert.EqualValues(t, 0, summary["failed"], logs.String())
	assert.Regexp(t, `run finished: \d+ items`, logs.String())
}

func TestSeasonalRunRecordsTheSeasonAndItsAnime(t *testing.T) {
	svc, sink, _, logs := newService(t)
	require.NoError(t, svc.ScrapeSeasonal(context.Background(), scraper.RunOptions{Concurrency: 8, DataTypes: []string{"main"}}, "SUMMER_2025"))

	assert.Positive(t, count(t, `SELECT count(*) FROM myanimelist_link WHERE type = 'anime'`))
	assert.Positive(t, count(t, `SELECT count(*) FROM anime_seasons WHERE season = 'SUMMER_2025'`))
	checkEvents(t, sink.events)
	for _, e := range sink.events {
		if e["ev"] == "item.queued" {
			assert.NotEqual(t, "cast", e["kind"], "--data main skips the cast lists")
			assert.NotEqual(t, "episodes", e["kind"], "--data main skips the episode lists")
		}
	}
	assert.Contains(t, logs.String(), "Completed seasonal anime scraping for SUMMER_2025")
}

func TestMangaRunWritesAWorkAndItsCharacters(t *testing.T) {
	svc, sink, _, _ := newService(t)
	require.NoError(t, svc.ScrapeMyAnimeListManga(context.Background(), scraper.RunOptions{Concurrency: 2},
		[]string{"https://myanimelist.net/manga/267/Hellsing"}))

	assert.EqualValues(t, 1, count(t, `SELECT count(*) FROM work WHERE mal_id = 267`))
	assert.Positive(t, count(t, `SELECT count(*) FROM work_character_link`))
	checkEvents(t, sink.events)
}
