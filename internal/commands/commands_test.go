package commands

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
)

// call is one ScraperService call a command made.
type call struct {
	method string
	opts   scraper.RunOptions
	sel    scraper.AnimeSelection
	urls   []string
	season string
	year   int
	pages  int
	specs  []scraper.ItemSpec
}

type fakeScraper struct{ calls []call }

func (f *fakeScraper) CollectMyAnimeList(_ context.Context, o scraper.RunOptions) error {
	f.calls = append(f.calls, call{method: "CollectMyAnimeList", opts: o})
	return nil
}
func (f *fakeScraper) CollectMyAnimeListManga(_ context.Context, o scraper.RunOptions, pages int) error {
	f.calls = append(f.calls, call{method: "CollectMyAnimeListManga", opts: o, pages: pages})
	return nil
}
func (f *fakeScraper) CollectNewlyAdded(_ context.Context, o scraper.RunOptions) error {
	f.calls = append(f.calls, call{method: "CollectNewlyAdded", opts: o})
	return nil
}
func (f *fakeScraper) ScrapeMyAnimeList(_ context.Context, o scraper.RunOptions, sel scraper.AnimeSelection) error {
	f.calls = append(f.calls, call{method: "ScrapeMyAnimeList", opts: o, sel: sel})
	return nil
}
func (f *fakeScraper) ScrapeMyAnimeListManga(_ context.Context, o scraper.RunOptions, urls []string) error {
	f.calls = append(f.calls, call{method: "ScrapeMyAnimeListManga", opts: o, urls: urls})
	return nil
}
func (f *fakeScraper) ScrapeSeasonal(_ context.Context, o scraper.RunOptions, s string) error {
	f.calls = append(f.calls, call{method: "ScrapeSeasonal", opts: o, season: s})
	return nil
}
func (f *fakeScraper) ScrapeYear(_ context.Context, o scraper.RunOptions, y int) error {
	f.calls = append(f.calls, call{method: "ScrapeYear", opts: o, year: y})
	return nil
}
func (f *fakeScraper) ScrapeItems(_ context.Context, o scraper.RunOptions, specs []scraper.ItemSpec) error {
	f.calls = append(f.calls, call{method: "ScrapeItems", opts: o, specs: specs})
	return nil
}

type fakeDedupe struct{ ran bool }

func (f *fakeDedupe) Deduplicate(context.Context) error { f.ran = true; return nil }

type fakeAnime struct{ anime.AnimeServiceImpl }

func (fakeAnime) ValidateIntegrity(context.Context) (*anime.Integrity, error) {
	return &anime.Integrity{Total: 3, Linked: 3}, nil
}

// run executes one command line against fakes and returns what it called,
// what it logged, and the exit code.
func run(t *testing.T, args ...string) ([]call, string, int) {
	t.Helper()
	fs := &fakeScraper{}
	var logs bytes.Buffer
	newAppHook = func(context.Context) (*app, error) {
		return &app{
			log:     logger.NewWithClock(logger.LevelDebug, &logs, time.Now),
			scraper: fs,
			anime:   fakeAnime{},
			dedupe:  &fakeDedupe{},
		}, nil
	}
	exitCode = 0
	t.Cleanup(func() { newAppHook = nil; exitCode = 0 })
	code := Execute(args)
	return fs.calls, logs.String(), code
}

func TestTheProductionCronJobCommandLines(t *testing.T) {
	// job/values/anime_scraper: "scrape new --climit 1 --csite myanimelist --cheadless && scrape -n --site myanimelist --headless --limit 1"
	calls, _, code := run(t, "scrape", "new", "--climit", "1", "--csite", "myanimelist", "--cheadless")
	require.Equal(t, 0, code)
	require.Len(t, calls, 1)
	assert.Equal(t, "CollectNewlyAdded", calls[0].method)
	assert.Equal(t, scraper.RunOptions{Concurrency: 1, Headless: true}, calls[0].opts)

	calls, _, _ = run(t, "scrape", "-n", "--site", "myanimelist", "--headless", "--limit", "1")
	require.Len(t, calls, 1)
	assert.Equal(t, "ScrapeMyAnimeList", calls[0].method)
	assert.True(t, calls[0].sel.OnlyNew)
	assert.Nil(t, calls[0].sel.URLs, "no URLs means every recorded link")
	assert.Equal(t, scraper.RunOptions{Concurrency: 1, Headless: true}, calls[0].opts)

	// The Node CLI's two-letter short flags.
	calls, _, _ = run(t, "scrape", "new", "-cl", "2", "-cs", "myanimelist", "-ch")
	require.Len(t, calls, 1)
	assert.Equal(t, scraper.RunOptions{Concurrency: 2, Headless: true}, calls[0].opts)
}

func TestScraperAPITriggerCommandLines(t *testing.T) {
	calls, _, _ := run(t, "seasonal", "--season", "WINTER_2027", "--headless", "--limit", "3", "--data", "main,episodes")
	require.Len(t, calls, 1)
	assert.Equal(t, "WINTER_2027", calls[0].season)
	assert.Equal(t, []string{"main", "episodes"}, calls[0].opts.DataTypes)

	calls, _, _ = run(t, "year", "2026", "--headless", "--limit", "2")
	require.Len(t, calls, 1)
	assert.Equal(t, 2026, calls[0].year)

	calls, _, _ = run(t, "scrape", "--site", "myanimelist", "--headless", "--limit", "1", "--data", "main",
		"https://myanimelist.net/anime/1/Cowboy_Bebop", "https://myanimelist.net/anime/5/x")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"https://myanimelist.net/anime/1/Cowboy_Bebop", "https://myanimelist.net/anime/5/x"}, calls[0].sel.URLs,
		"titles from the admin panel are scraped, not the whole catalogue")

	calls, _, _ = run(t, "scrape", "--site", "myanimelist", "--headless", "--limit", "1", "--new", "--days", "7")
	require.Len(t, calls, 1)
	assert.Equal(t, 7, calls[0].sel.Days)

	calls, _, _ = run(t, "scrape", "manga", "--headless", "--limit", "2", "https://myanimelist.net/manga/2/Berserk")
	require.Len(t, calls, 1)
	assert.Equal(t, "ScrapeMyAnimeListManga", calls[0].method)
	assert.Equal(t, []string{"https://myanimelist.net/manga/2/Berserk"}, calls[0].urls)

	calls, _, _ = run(t, "collect", "--site", "myanimelist", "--headless", "--limit", "1")
	require.Len(t, calls, 1)
	assert.Equal(t, "CollectMyAnimeList", calls[0].method)

	calls, _, _ = run(t, "collect", "manga", "--headless", "--limit", "1", "--pages", "40")
	require.Len(t, calls, 1)
	assert.Equal(t, 40, calls[0].pages)

	calls, _, code := run(t, "items", "--headless", "--limit", "1",
		"https://myanimelist.net/anime/1/Cowboy_Bebop",
		`{"kind":"person","url":"https://myanimelist.net/people/118/x","givenName":"Romi","familyName":"Park"}`)
	require.Equal(t, 0, code)
	require.Len(t, calls, 1)
	require.Len(t, calls[0].specs, 2)
	assert.Equal(t, "voice_actor", calls[0].specs[1].Data.Type())
}

func TestScrapeMangaDataTypes(t *testing.T) {
	berserk := "https://myanimelist.net/manga/2/Berserk"

	// No --data: everything, as before (the manga_characters crawl included).
	calls, _, code := run(t, "scrape", "manga", "--headless", "--limit", "1", berserk)
	require.Equal(t, 0, code)
	require.Len(t, calls, 1)
	assert.Equal(t, scraper.RunOptions{Concurrency: 1, Headless: true}, calls[0].opts)

	// What scraper-api sends for "metadata only".
	calls, logs, _ := run(t, "scrape", "manga", "--headless", "--limit", "1", "--data", "main", berserk)
	require.Len(t, calls, 1)
	assert.Equal(t, scraper.RunOptions{Concurrency: 1, Headless: true, DataTypes: []string{"main"}}, calls[0].opts)
	assert.Equal(t, []string{berserk}, calls[0].urls)
	assert.Contains(t, logs, "Scraping only: main (+ main)")

	calls, _, _ = run(t, "scrape", "manga", "-D", "main,characters")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"main", "characters"}, calls[0].opts.DataTypes)

	// episodes means nothing for manga: dropped, not an error.
	calls, logs, _ = run(t, "scrape", "manga", "-D", "characters,episodes")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"characters"}, calls[0].opts.DataTypes)
	assert.Contains(t, logs, "Ignoring --data episodes: manga have no episodes")

	// Only episodes is metadata only, not "everything".
	calls, _, _ = run(t, "scrape", "manga", "-D", "episodes")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"main"}, calls[0].opts.DataTypes)

	// Unknown values warn, as on the anime commands.
	calls, logs, _ = run(t, "scrape", "manga", "-D", "main,bogus")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"main"}, calls[0].opts.DataTypes)
	assert.Contains(t, logs, "Ignoring unknown --data values: bogus")
}

func TestShortFlagsAndDefaults(t *testing.T) {
	// -h is headless, not help; -l defaults to 5 for scrape and 50 for seasonal.
	calls, _, _ := run(t, "scrape", "-s", "myanimelist", "-h")
	require.Len(t, calls, 1)
	assert.Equal(t, scraper.RunOptions{Concurrency: 5, Headless: true}, calls[0].opts)

	calls, _, _ = run(t, "seasonal", "-s", "SUMMER_2025", "-D", "characters")
	require.Len(t, calls, 1)
	assert.Equal(t, 50, calls[0].opts.Concurrency)
	assert.False(t, calls[0].opts.Headless)

	calls, _, _ = run(t, "items", "-l", "4", "https://myanimelist.net/anime/1/x")
	require.Len(t, calls, 1)
	assert.Equal(t, 4, calls[0].opts.Concurrency)
}

func TestFilesAndExclusions(t *testing.T) {
	dir := t.TempDir()
	urls := filepath.Join(dir, "urls.json")
	exclude := filepath.Join(dir, "exclude.txt")
	require.NoError(t, os.WriteFile(urls, []byte(`["https://myanimelist.net/anime/1/a","https://myanimelist.net/anime/2/b"]`), 0o600))
	require.NoError(t, os.WriteFile(exclude, []byte("https://myanimelist.net/anime/2/b\n"), 0o600))

	calls, _, _ := run(t, "scrape", "-s", "myanimelist", "-f", urls, "-e", exclude)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"https://myanimelist.net/anime/1/a", "https://myanimelist.net/anime/2/b"}, calls[0].sel.URLs)
	assert.Contains(t, calls[0].sel.Excluded, "https://myanimelist.net/anime/2/b")
}

func TestBadInputIsReportedNotRun(t *testing.T) {
	calls, logs, _ := run(t, "seasonal", "-s", "AUTUMN_2025")
	assert.Empty(t, calls)
	assert.Contains(t, logs, "Invalid season format: AUTUMN_2025")

	calls, logs, _ = run(t, "year", "1800")
	assert.Empty(t, calls)
	assert.Contains(t, logs, "Invalid year: 1800")

	calls, logs, code := run(t, "items", "https://example.com/anime/1")
	assert.Empty(t, calls)
	assert.Contains(t, logs, "No items to scrape.")
	assert.Equal(t, 1, code, "a run with nothing to do fails the pod")

	calls, logs, _ = run(t, "scrape", "-s", "kitsu")
	assert.Empty(t, calls)
	assert.Contains(t, logs, "Site kitsu not found")

	_, logs, _ = run(t, "seasonal", "-s", "SUMMER_2025", "-D", "main,bogus")
	assert.Contains(t, logs, "Ignoring unknown --data values: bogus")

	// scrape with no --site does nothing, as in Node.
	calls, _, _ = run(t, "scrape")
	assert.Empty(t, calls)
}

func TestMaintenanceCommands(t *testing.T) {
	_, logs, code := run(t, "validate")
	assert.Equal(t, 0, code)
	assert.Contains(t, logs, "- Total Anime: 3")
	assert.Contains(t, logs, "All anime records are properly linked to MyAnimeList!")

	_, _, code = run(t, "deduplicate")
	assert.Equal(t, 0, code)
}
