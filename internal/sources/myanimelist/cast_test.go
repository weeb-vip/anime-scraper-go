package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
)

// Fakes for the cast, character, person and episode handlers ("cs").

type csLoader struct {
	pages   map[string]string // url -> HTML, or "testdata:<file>"
	errs    map[string]error
	partial map[string]bool
	loaded  []string
	opts    []fetch.Options
}

func (l *csLoader) Load(_ context.Context, url string, opts fetch.Options) (*fetch.Page, error) {
	l.loaded = append(l.loaded, url)
	l.opts = append(l.opts, opts)
	if err := l.errs[url]; err != nil {
		return nil, err
	}
	body, ok := l.pages[url]
	if !ok {
		return nil, fmt.Errorf("csLoader: no page for %s", url)
	}
	if name, ok := strings.CutPrefix(body, "testdata:"); ok {
		b, err := os.ReadFile(filepath.Join("parse", "testdata", name))
		if err != nil {
			return nil, err
		}
		body = string(b)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	return &fetch.Page{URL: url, Doc: doc, Partial: l.partial[url]}, nil
}

type csQueue struct{ items []progress.Data }

func (q *csQueue) Queue(_ context.Context, d progress.Data) { q.items = append(q.items, d) }

type csLine struct {
	level   logger.Level
	message string
}

type csLog struct {
	mu    *sync.Mutex
	lines *[]csLine
}

func newCSLog() csLog { return csLog{mu: &sync.Mutex{}, lines: &[]csLine{}} }

func (l csLog) add(level logger.Level, f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.lines = append(*l.lines, csLine{level, fmt.Sprintf(f, a...)})
}
func (l csLog) Debug(_ context.Context, f string, a ...any) { l.add(logger.LevelDebug, f, a...) }
func (l csLog) Info(_ context.Context, f string, a ...any)  { l.add(logger.LevelInfo, f, a...) }
func (l csLog) Warn(_ context.Context, f string, a ...any)  { l.add(logger.LevelWarn, f, a...) }
func (l csLog) Error(_ context.Context, f string, a ...any) { l.add(logger.LevelError, f, a...) }
func (l csLog) Item(level logger.Level, _, m string)        { l.add(level, "%s", m) }
func (l csLog) Named(string) logger.Logger                  { return l }

func (l csLog) at(level logger.Level) []string {
	var out []string
	for _, line := range *l.lines {
		if line.level == level {
			out = append(out, line.message)
		}
	}
	return out
}

type csProfile struct {
	malID   int
	profile anime_character.Profile
}

type csCharacterLink struct {
	animeID, legacyID string
	malID             *int
	role              string
}

type csStaffLink struct {
	characterID, staffID, characterName, given, family string
}

// csAnime records the writes the handlers make. Embedding the interface
// leaves the methods these handlers never call unimplemented.
type csAnime struct {
	anime.AnimeServiceImpl
	characters     []anime_character.AnimeCharacter
	characterLinks []csCharacterLink
	profiles       []csProfile
	staff          []anime_staff.AnimeStaff
	staffLinks     []csStaffLink
	episodes       []anime_episode.AnimeEpisode

	characterErr, linkErr, profileErr, staffErr, episodeErr error
}

func (a *csAnime) UpsertCharacter(_ context.Context, animeID string, c *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error) {
	a.characters = append(a.characters, *c)
	if a.characterErr != nil {
		return nil, a.characterErr
	}
	out := *c
	out.ID = "char-" + c.Name
	return &out, nil
}

func (a *csAnime) LinkCharacterToAnime(_ context.Context, animeID string, legacy *anime_character.AnimeCharacter, malID *int, role string) (*anime_character.AnimeCharacter, error) {
	a.characterLinks = append(a.characterLinks, csCharacterLink{animeID, legacy.ID, malID, role})
	return legacy, a.linkErr
}

func (a *csAnime) UpdateCharacterProfile(_ context.Context, malID int, p anime_character.Profile) error {
	a.profiles = append(a.profiles, csProfile{malID, p})
	return a.profileErr
}

func (a *csAnime) UpsertStaff(_ context.Context, s *anime_staff.AnimeStaff) (*anime_staff.AnimeStaff, error) {
	a.staff = append(a.staff, *s)
	if a.staffErr != nil {
		return nil, a.staffErr
	}
	out := *s
	out.ID = "staff-" + s.FamilyName + "," + s.GivenName
	return &out, nil
}

func (a *csAnime) LinkCharacterToStaff(_ context.Context, characterID, staffID, characterName, given, family string) error {
	a.staffLinks = append(a.staffLinks, csStaffLink{characterID, staffID, characterName, given, family})
	return nil
}

func (a *csAnime) UpsertEpisode(_ context.Context, animeID string, ep *anime_episode.AnimeEpisode) (*anime_episode.AnimeEpisode, error) {
	a.episodes = append(a.episodes, *ep)
	if a.episodeErr != nil {
		return nil, a.episodeErr
	}
	return ep, nil
}

type csHarness struct {
	deps   *Deps
	loader *csLoader
	queue  *csQueue
	anime  *csAnime
	log    csLog
}

func newCSHarness(pages map[string]string) *csHarness {
	h := &csHarness{
		loader: &csLoader{pages: pages, errs: map[string]error{}, partial: map[string]bool{}},
		queue:  &csQueue{},
		anime:  &csAnime{},
		log:    newCSLog(),
	}
	h.deps = &Deps{Loader: h.loader, Queue: h.queue, Anime: h.anime, Log: h.log}
	return h
}

func csStr(s string) *string { return &s }

const csFMAB = "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood"

// The Node characterRetry.spec cast page: one character with one voice actor.
const csOneCharacter = `<div class="anime-character-container js-anime-character-container">
<table class="js-anime-character-table"><tr>
 <td><div class="picSurround"><a href="/character/11/Edward_Elric"><img data-src="https://cdn/ed.jpg"></a></div></td>
 <td><div></div><div></div>
  <div class="spaceit_pad"><a href="https://myanimelist.net/character/11/Edward_Elric"><h3 class="h3_character_name">Elric, Edward</h3></a></div>
  <div class="spaceit_pad">Main&nbsp;</div></td>
 <td><table><tr class="js-anime-character-va-lang"><td>
  <div class="spaceit_pad"><a href="https://myanimelist.net/people/118/Romi_Park">Park, Romi</a></div>
  <div class="spaceit_pad">Japanese</div></td><td><img data-src="https://cdn/romi.jpg"></td></tr></table></td>
</tr></table></div>`

// characterRetry.spec: "queue tasks that let errors reach the cluster".
func TestCastScraper_QueuesCharacterAndVoiceActor(t *testing.T) {
	h := newCSHarness(map[string]string{"https://myanimelist.net/anime/5114/characters": csOneCharacter})
	err := NewCastScraper(h.deps).Handle(context.Background(), progress.Data{
		"url": "https://myanimelist.net/anime/5114", "id": "anime-1", "type": "characters_staff",
	})
	require.NoError(t, err)

	assert.Equal(t, []progress.Data{
		{
			"url":            "https://myanimelist.net/character/11/Edward_Elric",
			"animeId":        "anime-1",
			"characterName":  "Elric, Edward",
			"malCharacterId": 11,
			"type":           "character",
		},
		{
			"url":        "https://myanimelist.net/people/118/Romi_Park",
			"givenName":  "Romi",
			"familyName": "Park",
			"type":       "voice_actor",
		},
	}, h.queue.items)
	for _, q := range h.queue.items {
		assert.NotEqual(t, progress.KindPage, progress.ClassifyItem(q))
	}

	animeID := "anime-1"
	assert.Equal(t, []anime_character.AnimeCharacter{{
		AnimeID: &animeID, Name: "Elric, Edward", Image: csStr("https://cdn/ed.jpg"), Role: "Main",
	}}, h.anime.characters)
	eleven := 11
	assert.Equal(t, []csCharacterLink{{"anime-1", "char-Elric, Edward", &eleven, "Main"}}, h.anime.characterLinks)
	assert.Equal(t, []anime_staff.AnimeStaff{{
		GivenName: "Romi", FamilyName: "Park", Image: csStr("https://cdn/romi.jpg"), Language: csStr("Japanese"),
	}}, h.anime.staff)
	assert.Equal(t, []csStaffLink{{"char-Elric, Edward", "staff-Park,Romi", "Elric, Edward", "Romi", "Park"}}, h.anime.staffLinks)
	assert.Empty(t, h.log.at(logger.LevelWarn))
	assert.Equal(t, []string{"https://myanimelist.net/anime/5114/characters"}, h.loader.loaded)
	assert.False(t, h.loader.opts[0].BlockScripts, "the Node scraper did not block scripts on the cast page")
}

func TestCastScraper_RealPage(t *testing.T) {
	h := newCSHarness(map[string]string{csFMAB + "/characters": "testdata:cast_5114_fmab.html"})
	require.NoError(t, NewCastScraper(h.deps).Handle(context.Background(), progress.Data{"url": csFMAB, "id": 42, "type": "characters_staff"}))

	require.Len(t, h.anime.characters, 4)
	assert.Equal(t, "Elric, Alphonse", h.anime.characters[0].Name)
	assert.Equal(t, "42", *h.anime.characters[0].AnimeID)
	assert.Equal(t, "Supporting", h.anime.characters[3].Role)
	assert.Len(t, h.anime.staff, 14+14+1)
	assert.Len(t, h.anime.staffLinks, 29)

	var characters, actors int
	for _, q := range h.queue.items {
		switch q.Type() {
		case "character":
			characters++
			assert.Equal(t, "42", q["animeId"])
		case "voice_actor":
			actors++
		}
	}
	assert.Equal(t, 4, characters)
	assert.Equal(t, 29, actors) // duplicates are the tracker's to drop
	assert.Contains(t, h.queue.items, progress.Data{
		"url": "https://myanimelist.net/people/7763/Istv%C3%A1n_Bar%C3%A1th", "givenName": "István", "familyName": "Baráth", "type": "voice_actor",
	})
}

func TestCastScraper_FailuresAreWarningsAndQueueingGoesOn(t *testing.T) {
	data := progress.Data{"url": "https://myanimelist.net/anime/5114", "id": "anime-1"}
	page := map[string]string{"https://myanimelist.net/anime/5114/characters": csOneCharacter}

	t.Run("link to the shared character fails", func(t *testing.T) {
		h := newCSHarness(page)
		h.anime.linkErr = errors.New("deadlock")
		require.NoError(t, NewCastScraper(h.deps).Handle(context.Background(), data))
		assert.Equal(t, []string{"Could not link character Elric, Edward to anime anime-1: deadlock"}, h.log.at(logger.LevelWarn))
		assert.Len(t, h.anime.staff, 1, "voice actors are still saved")
		assert.Len(t, h.queue.items, 2)
	})

	t.Run("character row fails", func(t *testing.T) {
		h := newCSHarness(page)
		h.anime.characterErr = errors.New("QueryFailedError: boom")
		require.NoError(t, NewCastScraper(h.deps).Handle(context.Background(), data))
		assert.Equal(t, []string{"Error scraping character/staff block: QueryFailedError: boom"}, h.log.at(logger.LevelWarn))
		assert.Empty(t, h.anime.staff)
		// The link was read before the write failed, so it is still queued.
		require.Len(t, h.queue.items, 1)
		assert.Equal(t, "character", h.queue.items[0].Type())
	})

	t.Run("voice actor row fails", func(t *testing.T) {
		h := newCSHarness(page)
		h.anime.staffErr = errors.New("boom")
		require.NoError(t, NewCastScraper(h.deps).Handle(context.Background(), data))
		assert.Len(t, h.log.at(logger.LevelWarn), 1)
		assert.Len(t, h.queue.items, 2)
	})
}

func TestCastScraper_ReturnsWithoutFailing(t *testing.T) {
	ctx := context.Background()
	const castURL = "https://myanimelist.net/anime/5114/characters"
	data := progress.Data{"url": "https://myanimelist.net/anime/5114", "id": "anime-1"}

	t.Run("missing id", func(t *testing.T) {
		h := newCSHarness(nil)
		require.NoError(t, NewCastScraper(h.deps).Handle(ctx, progress.Data{"url": "https://myanimelist.net/anime/5114", "id": 0}))
		assert.Len(t, h.log.at(logger.LevelWarn), 1)
		assert.Contains(t, h.log.at(logger.LevelWarn)[0], "Missing url or id for character/staff scraping. Data: ")
		assert.Empty(t, h.loader.loaded)
	})

	t.Run("load failure is a warning", func(t *testing.T) {
		h := newCSHarness(nil)
		h.loader.errs[castURL] = errors.New("net::ERR_CONNECTION_RESET")
		require.NoError(t, NewCastScraper(h.deps).Handle(ctx, data))
		assert.Equal(t, []string{"Session error accessing https://myanimelist.net/anime/5114/characters: net::ERR_CONNECTION_RESET"}, h.log.at(logger.LevelWarn))
	})

	t.Run("404 finds nothing", func(t *testing.T) {
		h := newCSHarness(nil)
		h.loader.errs[castURL] = fetch.ErrNotFound
		require.NoError(t, NewCastScraper(h.deps).Handle(ctx, data))
		assert.Empty(t, h.log.at(logger.LevelWarn))
	})

	t.Run("no tables", func(t *testing.T) {
		h := newCSHarness(map[string]string{castURL: `<p>empty</p>`})
		require.NoError(t, NewCastScraper(h.deps).Handle(ctx, data))
		assert.Equal(t, []string{"No character/staff data found for https://myanimelist.net/anime/5114"}, h.log.at(logger.LevelDebug))
		assert.Empty(t, h.queue.items)
	})

	t.Run("partial page warns and carries on", func(t *testing.T) {
		h := newCSHarness(map[string]string{castURL: csOneCharacter})
		h.loader.partial[castURL] = true
		require.NoError(t, NewCastScraper(h.deps).Handle(ctx, data))
		assert.Equal(t, []string{"Continuing with partial page load for characters: https://myanimelist.net/anime/5114/characters"}, h.log.at(logger.LevelWarn))
		assert.Len(t, h.queue.items, 2)
	})
}

func TestCastScraper_RestrictedFailsForRetry(t *testing.T) {
	h := newCSHarness(nil)
	h.loader.errs["https://myanimelist.net/anime/5114/characters"] = fmt.Errorf("%w: x", ErrRestricted)
	err := NewCastScraper(h.deps).Handle(context.Background(), progress.Data{"url": "https://myanimelist.net/anime/5114", "id": "anime-1"})
	assert.ErrorIs(t, err, ErrRestricted)
}

func TestCastTruthyString(t *testing.T) {
	assert.Equal(t, "", castTruthyString(nil))
	assert.Equal(t, "", castTruthyString(""))
	assert.Equal(t, "", castTruthyString(0))
	assert.Equal(t, "", castTruthyString(float64(0)))
	assert.Equal(t, "0", castTruthyString("0"))
	assert.Equal(t, "42", castTruthyString(float64(42)))
	assert.Equal(t, "abc", castTruthyString("abc"))
}
