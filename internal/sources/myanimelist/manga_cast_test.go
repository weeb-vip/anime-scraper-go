package myanimelist

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

func mangaCastData() progress.Data {
	return progress.Data{"url": hellsingURL, "id": "work-267", "type": "manga_characters"}
}

func TestMangaCastScraper_SavesCharactersAndQueuesProfiles(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL + "/characters": "hellsing-characters.html"})
	title, summary := "アーカード", "A vampire."
	h.anime.existing = map[int]*anime_character.AnimeCharacter{
		601: {ID: "from-anime", Name: "Alucard", Title: &title, Summary: &summary},
	}

	if err := NewMangaCastScraper(h.deps).Handle(context.Background(), mangaCastData()); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(h.loader.urls, []string{hellsingURL + "/characters"}) {
		t.Errorf("loaded %v", h.loader.urls)
	}
	if len(h.works.linked) != 35 {
		t.Fatalf("linked %d characters, want 35", len(h.works.linked))
	}
	if got, want := h.works.linked[0], [4]string{"work-267", "from-anime", "Alucard", "Main"}; got != want {
		t.Errorf("first link = %v, want %v", got, want)
	}

	// Alucard already has a profile from the anime; the other 34 do not.
	if len(h.queue.items) != 34 {
		t.Fatalf("queued %d profiles, want 34", len(h.queue.items))
	}
	for _, item := range h.queue.items {
		if item["type"] != "character" || item["malCharacterId"] == 601 {
			t.Errorf("queued %v", item)
		}
		if !strings.HasPrefix(item.URL(), "https://myanimelist.net/character/") || item.String("characterName") == "" {
			t.Errorf("queued %v", item)
		}
		if len(item) != 4 {
			t.Errorf("queued keys %v", item)
		}
	}
	if warns := h.log.at(logger.LevelWarn); len(warns) != 0 {
		t.Errorf("warnings: %q", warns)
	}
	if got := h.log.at(logger.LevelDebug); !reflect.DeepEqual(got, []string{"Saved 35 characters for work work-267"}) {
		t.Errorf("debug = %q", got)
	}
}

var (
	mangaAlucard = parse.MangaCharacter{MalCharacterID: 601, Name: "Alucard", URL: "https://myanimelist.net/character/601/Alucard", Image: "alucard.jpg", Role: "Main"}
	mangaPip     = parse.MangaCharacter{MalCharacterID: 612, Name: "Bernadotte, Pip", URL: "https://myanimelist.net/character/612/Pip_Bernadotte", Role: "Supporting"}
)

func TestMangaCastScraper_SaveCharacters(t *testing.T) {
	t.Run("upserts by MAL id without touching legacy columns, and links the work", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		s := &mangaCastScraper{d: h.deps}
		s.saveCharacters(context.Background(), "work-267", []parse.MangaCharacter{mangaAlucard, mangaPip})

		img := "alucard.jpg"
		wantUpserts := []mangaUpsertCall{
			{601, anime_character.AnimeCharacter{Name: "Alucard", Image: &img}, anime_character.AnimeCharacter{AnimeID: nil, Role: "Main"}},
			{612, anime_character.AnimeCharacter{Name: "Bernadotte, Pip"}, anime_character.AnimeCharacter{AnimeID: nil, Role: "Supporting"}},
		}
		if !reflect.DeepEqual(h.anime.upserts, wantUpserts) {
			t.Errorf("upserts = %+v\nwant %+v", h.anime.upserts, wantUpserts)
		}
		wantLinks := [][4]string{
			{"work-267", "new-601", "Alucard", "Main"},
			{"work-267", "new-612", "Bernadotte, Pip", "Supporting"},
		}
		if !reflect.DeepEqual(h.works.linked, wantLinks) {
			t.Errorf("links = %v", h.works.linked)
		}
	})

	t.Run("links to the row an anime already created, and skips its profile", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		title, summary := "アーカード", "A vampire."
		h.anime.existing = map[int]*anime_character.AnimeCharacter{
			601: {ID: "from-anime", Name: "Alucard", Title: &title, Summary: &summary},
		}
		s := &mangaCastScraper{d: h.deps}
		need := s.saveCharacters(context.Background(), "work-267", []parse.MangaCharacter{mangaAlucard, mangaPip})

		if got := h.works.linked[0]; got != [4]string{"work-267", "from-anime", "Alucard", "Main"} {
			t.Errorf("link = %v", got)
		}
		if len(need) != 1 || need[0].MalCharacterID != 612 {
			t.Errorf("need profile = %+v", need)
		}
	})

	t.Run("an empty title and summary still need a profile", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		empty := ""
		h.anime.existing = map[int]*anime_character.AnimeCharacter{601: {ID: "x", Name: "Alucard", Title: &empty}}
		s := &mangaCastScraper{d: h.deps}
		if need := s.saveCharacters(context.Background(), "w", []parse.MangaCharacter{mangaAlucard}); len(need) != 1 {
			t.Errorf("need profile = %+v", need)
		}
	})

	t.Run("carries on past a character that fails to save", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		h.anime.failFor = 601
		s := &mangaCastScraper{d: h.deps}
		need := s.saveCharacters(context.Background(), "work-267", []parse.MangaCharacter{mangaAlucard, mangaPip})

		want := []string{"Error saving character Alucard for work work-267: db down"}
		if got := h.log.at(logger.LevelWarn); !reflect.DeepEqual(got, want) {
			t.Errorf("warnings = %q", got)
		}
		if len(h.works.linked) != 1 || len(need) != 1 || need[0].MalCharacterID != 612 {
			t.Errorf("linked %v, need %v", h.works.linked, need)
		}
	})

	t.Run("a failed work link is a warning too", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		h.works.linkErr = errors.New("violates foreign key")
		s := &mangaCastScraper{d: h.deps}
		need := s.saveCharacters(context.Background(), "work-267", []parse.MangaCharacter{mangaPip})
		if len(need) != 0 || len(h.log.at(logger.LevelWarn)) != 1 {
			t.Errorf("need %v, warnings %q", need, h.log.at(logger.LevelWarn))
		}
	})
}

func TestMangaCastScraper_ReturnsWithoutFailing(t *testing.T) {
	cases := []struct {
		name    string
		data    progress.Data
		pages   map[string]string
		loadErr error
		level   logger.Level
		message string
	}{
		{
			name:    "missing id",
			data:    progress.Data{"url": hellsingURL, "type": "manga_characters"},
			level:   logger.LevelWarn,
			message: `Missing url or id for manga character scraping. Data: {"type":"manga_characters","url":"` + hellsingURL + `"}`,
		},
		{
			name:    "load error",
			data:    mangaCastData(),
			loadErr: errors.New("target closed"),
			level:   logger.LevelWarn,
			message: "Session error accessing " + hellsingURL + "/characters: target closed",
		},
		{
			name:    "no characters on the page",
			data:    mangaCastData(),
			pages:   map[string]string{hellsingURL + "/characters": `<div id="content"><p>No characters</p></div>`},
			level:   logger.LevelDebug,
			message: "No characters found for " + hellsingURL,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newMangaHarness(t, tc.pages)
			h.loader.err = tc.loadErr
			if err := NewMangaCastScraper(h.deps).Handle(context.Background(), tc.data); err != nil {
				t.Fatalf("err = %v", err)
			}
			if got := h.log.at(tc.level); !reflect.DeepEqual(got, []string{tc.message}) {
				t.Errorf("log = %q, want %q", got, tc.message)
			}
			if len(h.queue.items) != 0 || len(h.works.linked) != 0 {
				t.Errorf("did work it should not have")
			}
		})
	}
}
