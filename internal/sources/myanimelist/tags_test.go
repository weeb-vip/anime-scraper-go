package myanimelist

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

type tagCall struct {
	kind   taxonomy.MediaKind
	id     string
	source string
	keys   []string
	names  []string
}

// fakeTagger records SetSourceTags calls and returns err.
type fakeTagger struct {
	calls []tagCall
	err   error
}

func (f *fakeTagger) SetSourceTags(_ context.Context, kind taxonomy.MediaKind, id, source string, tags []taxonomy.SourceTag) error {
	c := tagCall{kind: kind, id: id, source: source}
	for _, t := range tags {
		c.keys = append(c.keys, t.Key)
		c.names = append(c.names, t.Name)
	}
	f.calls = append(f.calls, c)
	return f.err
}

func TestAnimePageScraper_RecordsTags(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	tagger := &fakeTagger{}
	h.deps.Tags = tagger

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.URLData(fmabURL)); err != nil {
		t.Fatal(err)
	}
	want := []tagCall{{
		kind: taxonomy.MediaAnime, id: "anime-1", source: "myanimelist",
		keys:  []string{"anime:1", "anime:2", "anime:8", "anime:10", "anime:38", "anime:27"},
		names: []string{"Action", "Adventure", "Drama", "Fantasy", "Military", "Shounen"},
	}}
	if !reflect.DeepEqual(tagger.calls, want) {
		t.Errorf("calls = %+v, want %+v", tagger.calls, want)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
}

func TestAnimePageScraper_TagErrorWarnsAndCarriesOn(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.deps.Tags = &fakeTagger{err: errors.New("taxonomy down")}

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.URLData(fmabURL)); err != nil {
		t.Fatal(err)
	}
	w := h.scope.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "Could not record MyAnimeList tags for anime anime-1: taxonomy down") {
		t.Errorf("warnings = %q", w)
	}
	if len(h.records.urls) != 1 {
		t.Errorf("scrape not recorded")
	}
}

func TestAnimePageScraper_NilTaggerSkipsTags(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.URLData(fmabURL)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.log.String(), "MyAnimeList tags") {
		t.Errorf("tags logged with no tagger:\n%s", h.log.String())
	}
}

func TestMangaPageScraper_RecordsTags(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	tagger := &fakeTagger{}
	h.deps.Tags = tagger

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	want := []tagCall{{
		kind: taxonomy.MediaWork, id: "work-1", source: "myanimelist",
		keys:  []string{"manga:1", "manga:14", "manga:37", "manga:50", "manga:58", "manga:32", "manga:41"},
		names: []string{"Action", "Horror", "Supernatural", "Adult Cast", "Gore", "Vampire", "Seinen"},
	}}
	if !reflect.DeepEqual(tagger.calls, want) {
		t.Errorf("calls = %+v, want %+v", tagger.calls, want)
	}
	if warns := h.log.at(logger.LevelWarn); len(warns) != 0 {
		t.Errorf("warnings = %q", warns)
	}
}

func TestMangaPageScraper_TagErrorWarnsAndCarriesOn(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.deps.Tags = &fakeTagger{err: errors.New("taxonomy down")}

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	want := []string{"Could not record MyAnimeList tags for work work-1: taxonomy down"}
	if got := h.log.at(logger.LevelWarn); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
	if len(h.records.urls) != 1 {
		t.Errorf("scrape not recorded")
	}
}

func TestMangaPageScraper_NilTaggerSkipsTags(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	for _, level := range []logger.Level{logger.LevelDebug, logger.LevelWarn} {
		for _, line := range h.log.at(level) {
			if strings.Contains(line, "MyAnimeList tags") {
				t.Errorf("tags logged with no tagger: %q", line)
			}
		}
	}
}
