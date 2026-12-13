//go:build integration

package dbtest

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

func TestAnimeUpsertInsertDropsFalsyFields(t *testing.T) {
	reset(t)
	repo := anime.NewAnimeRepository(database)
	a, err := repo.Upsert(ctx(), &anime.Anime{
		TitleEn:   ptr("Cowboy Bebop"),
		TitleJp:   ptr("カウボーイビバップ"),
		Status:    ptr(""),
		Episodes:  ptr(0),
		Genres:    types.JSONList{},
		Studios:   nil,
		Licensors: types.JSONList{"Bandai"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, a.ID)
	assert.Nil(t, a.Status)
	assert.Nil(t, a.Episodes)
	assert.Equal(t, "anime", *a.Type, "column default")
	assert.Equal(t, "cowboy-bebop", *a.URLSlug, "trigger")
	assert.False(t, a.CreatedAt.IsZero())
	assert.Equal(t, "[]", *rawString(t, `SELECT genres FROM anime WHERE id = ?`, a.ID), "[] is truthy in JS")
	assert.Nil(t, rawString(t, `SELECT studios FROM anime WHERE id = ?`, a.ID))
	assert.Equal(t, `["Bandai"]`, *rawString(t, `SELECT licensors FROM anime WHERE id = ?`, a.ID))
}

func TestAnimeUpsertMatching(t *testing.T) {
	reset(t)
	repo := anime.NewAnimeRepository(database)
	first, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("A"), TitleJp: ptr("あ"), Synopsis: ptr("one"), Episodes: ptr(12)})
	require.NoError(t, err)
	tick()

	// both titles: matched, falsy fields leave the stored values alone
	second, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("A"), TitleJp: ptr("あ"), Synopsis: ptr("two"), Episodes: ptr(0)})
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, "two", *second.Synopsis)
	assert.Equal(t, 12, *second.Episodes)
	assert.True(t, second.UpdatedAt.After(first.UpdatedAt), "updated_at moves")
	assert.True(t, second.CreatedAt.Equal(first.CreatedAt))
	assert.Equal(t, first.URLSlug, second.URLSlug, "slug never recomputed")

	// both titles, jp differs: no match even though title_en matches
	other, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("A"), TitleJp: ptr("い")})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, other.ID)
	assert.Equal(t, "a-anime", *other.URLSlug, "slug disambiguated by type when no year")

	// only title_jp
	byJp, err := repo.Upsert(ctx(), &anime.Anime{TitleJp: ptr("い"), Rating: ptr("R")})
	require.NoError(t, err)
	assert.Equal(t, other.ID, byJp.ID)

	// empty title_en is falsy, so it is matched on title_jp alone
	byJp2, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr(""), TitleJp: ptr("い")})
	require.NoError(t, err)
	assert.Equal(t, other.ID, byJp2.ID)
	assert.Equal(t, "A", *byJp2.TitleEn)

	// explicit id wins over titles
	byID, err := repo.Upsert(ctx(), &anime.Anime{ID: first.ID, TitleEn: ptr("A renamed"), TitleJp: ptr("い")})
	require.NoError(t, err)
	assert.Equal(t, first.ID, byID.ID)
	assert.Equal(t, "A renamed", *byID.TitleEn)

	// unknown id inserts with that id
	id := "2b1f5f5e-0f4b-4a4e-9e0e-6f1e2f6b8a11"
	fresh, err := repo.Upsert(ctx(), &anime.Anime{ID: id, TitleEn: ptr("A renamed")})
	require.NoError(t, err)
	assert.Equal(t, id, fresh.ID)

	// no titles, no id: Node's `title_jp = NULL` matched nothing -> insert
	n0 := rawInt(t, `SELECT count(*) FROM anime`)
	_, err = repo.Upsert(ctx(), &anime.Anime{Synopsis: ptr("nameless")})
	require.NoError(t, err)
	assert.Equal(t, n0+1, rawInt(t, `SELECT count(*) FROM anime`))
}

func TestAnimeQueries(t *testing.T) {
	reset(t)
	repo := anime.NewAnimeRepository(database)
	links := linkrepo.NewMyanimelistLinkRepository(database)
	d1, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Dup"), TitleJp: ptr("1"), Source: ptr("Manga")})
	d2, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Dup"), TitleJp: ptr("2")})
	solo, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Solo")})
	_, _ = repo.Upsert(ctx(), &anime.Anime{TitleJp: ptr("no en 1")})
	_, _ = repo.Upsert(ctx(), &anime.Anime{TitleJp: ptr("no en 2")})

	dups, err := repo.Duplicates(ctx())
	require.NoError(t, err)
	ids := []string{}
	for _, d := range dups {
		ids = append(ids, d.ID)
	}
	assert.ElementsMatch(t, []string{d1.ID, d2.ID}, ids, "NULL title_en is not a duplicate group")

	src, err := repo.Source(ctx(), d1.ID)
	require.NoError(t, err)
	assert.Equal(t, "Manga", src)
	src, err = repo.Source(ctx(), d2.ID)
	require.NoError(t, err)
	assert.Equal(t, "", src)
	src, err = repo.Source(ctx(), "00000000-0000-0000-0000-000000000000")
	require.NoError(t, err)
	assert.Equal(t, "", src)

	before, _ := repo.FindByID(ctx(), solo.ID)
	tick()
	require.NoError(t, repo.SetSourceWork(ctx(), solo.ID, "11111111-1111-1111-1111-111111111111"))
	after, _ := repo.FindByID(ctx(), solo.ID)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", *after.SourceWorkID)
	assert.True(t, after.UpdatedAt.After(before.UpdatedAt))

	_, err = links.Upsert(ctx(), linkrepo.UpsertInput{Type: linkrepo.RecordAnime, Name: "Solo", Link: "https://myanimelist.net/anime/1/Solo", AnimeID: solo.ID})
	require.NoError(t, err)
	total, _ := repo.Count(ctx())
	linked, err := repo.LinkedCount(ctx())
	require.NoError(t, err)
	orphaned, err := repo.Orphaned(ctx())
	require.NoError(t, err)
	assert.Equal(t, int64(5), total)
	assert.Equal(t, int64(1), linked)
	assert.Len(t, orphaned, 4)

	seasons := anime_season.NewAnimeSeasonRepository(database)
	_, err = seasons.Upsert(ctx(), &anime_season.AnimeSeason{AnimeID: d2.ID, Season: "SPRING_2024"})
	require.NoError(t, err)
	require.NoError(t, repo.Delete(ctx(), d2.ID))
	gone, err := repo.FindByID(ctx(), d2.ID)
	require.NoError(t, err)
	assert.Nil(t, gone)
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM anime_seasons`), "seasons cascade")
}

func TestAnimeWithGenresAfter(t *testing.T) {
	reset(t)
	repo := anime.NewAnimeRepository(database)
	var withGenres []string
	for i := 0; i < 5; i++ {
		a, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr(fmt.Sprintf("G%d", i)), Genres: types.JSONList{"Action", fmt.Sprint(i)}})
		require.NoError(t, err)
		withGenres = append(withGenres, a.ID)
	}
	_, err := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("no genres")})
	require.NoError(t, err)
	for _, raw := range []string{"[]", "", "null", " [] "} {
		require.NoError(t, database.DB.Exec(`INSERT INTO anime (title_en, genres) VALUES ('empty', ?)`, raw).Error)
	}

	var got []anime.Anime
	after := ""
	for {
		page, err := repo.WithGenresAfter(ctx(), after, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		assert.LessOrEqual(t, len(page), 2)
		got = append(got, page...)
		after = page[len(page)-1].ID
	}
	ids := []string{}
	for _, a := range got {
		ids = append(ids, a.ID)
		assert.Equal(t, "Action", a.Genres[0])
		assert.NotNil(t, a.TitleEn)
	}
	assert.ElementsMatch(t, withGenres, ids)
	assert.IsIncreasing(t, ids)
}

func TestMyanimelistLinkUpsert(t *testing.T) {
	reset(t)
	repo := linkrepo.NewMyanimelistLinkRepository(database)
	url := "https://myanimelist.net/anime/100/Merowlink"

	l, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Kikou Ryouhei Merowlink", Link: url, AnimeID: "aid"})
	require.NoError(t, err)
	assert.Equal(t, 1, l.ID)
	assert.Equal(t, linkrepo.RecordAnime, l.Type, "type defaults to anime")
	assert.Equal(t, "aid", *l.RecordID, "anime_id mirrored")
	tick()

	// same link, new name: one row, renamed; empty anime id leaves the target
	l2, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Armor Hunter Mellowlink", Link: url, Type: linkrepo.RecordAnime})
	require.NoError(t, err)
	assert.Equal(t, l.ID, l2.ID)
	assert.Equal(t, "Armor Hunter Mellowlink", l2.Name)
	assert.Equal(t, "aid", *l2.AnimeID)
	assert.True(t, l2.UpdatedAt.After(l.UpdatedAt))

	// new link, same name+type: falls back to name+type and moves the link
	l3, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Armor Hunter Mellowlink", Link: url + "2", Type: linkrepo.RecordAnime})
	require.NoError(t, err)
	assert.Equal(t, l.ID, l3.ID)
	assert.Equal(t, url+"2", l3.Link)

	// explicit record id is not overwritten by anime id
	m, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Manga", Link: "https://myanimelist.net/manga/5", Type: linkrepo.RecordManga, RecordID: "wid", AnimeID: "x"})
	require.NoError(t, err)
	assert.Equal(t, "wid", *m.RecordID)

	// unresolved link
	_, err = repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Later", Link: "https://myanimelist.net/manga/6", Type: linkrepo.RecordManga})
	require.NoError(t, err)

	r, err := repo.ResolveByLink(ctx(), "https://myanimelist.net/manga/5")
	require.NoError(t, err)
	assert.Equal(t, &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: "wid"}, r)
	r, err = repo.ResolveByLink(ctx(), "https://myanimelist.net/manga/6")
	require.NoError(t, err)
	assert.Nil(t, r)
	r, err = repo.ResolveByLink(ctx(), "https://nowhere")
	require.NoError(t, err)
	assert.Nil(t, r)

	// legacy row: record_id NULL falls back to anime_id
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (name, link, type, anime_id) VALUES ('old', 'https://old', 'anime', 'legacy')`).Error)
	r, err = repo.ResolveByLink(ctx(), "https://old")
	require.NoError(t, err)
	assert.Equal(t, "legacy", r.RecordID)

	manga, err := repo.FindAllByType(ctx(), linkrepo.RecordManga)
	require.NoError(t, err)
	assert.Len(t, manga, 2)
}

func TestMyanimelistLinkFindNewAnime(t *testing.T) {
	reset(t)
	repo := linkrepo.NewMyanimelistLinkRepository(database)
	for i, age := range []string{"0 hours", "30 hours", "10 days"} {
		require.NoError(t, database.DB.Exec(fmt.Sprintf(
			`INSERT INTO myanimelist_link (name, link, type, created_at) VALUES (?, ?, 'anime', (now() at time zone 'utc') - interval '%s')`, age),
			fmt.Sprint("n", i), fmt.Sprint("l", i)).Error)
	}
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (name, link, type) VALUES ('m', 'lm', 'manga')`).Error)

	got, err := repo.FindNewAnime(ctx(), 0)
	require.NoError(t, err)
	assert.Len(t, got, 1, "days < 1 means 1")
	got, err = repo.FindNewAnime(ctx(), 2)
	require.NoError(t, err)
	assert.Len(t, got, 2)
	got, err = repo.FindNewAnime(ctx(), 30)
	require.NoError(t, err)
	assert.Len(t, got, 3)
}

func TestAnimeLinksForYear(t *testing.T) {
	reset(t)
	repo := linkrepo.NewMyanimelistLinkRepository(database)
	animeRepo := anime.NewAnimeRepository(database)
	d := func(s string) *time.Time { v, _ := time.Parse("2006-01-02", s); return &v }

	mk := func(name string, start, end *time.Time, status string, viaRecord bool) {
		a, err := animeRepo.Upsert(ctx(), &anime.Anime{TitleEn: ptr(name), StartDate: start, EndDate: end, Status: ptr(status)})
		require.NoError(t, err)
		in := linkrepo.UpsertInput{Name: name, Link: "mal/" + name, Type: linkrepo.RecordAnime}
		if viaRecord {
			in.RecordID = a.ID
		} else {
			in.AnimeID = a.ID
		}
		_, err = repo.Upsert(ctx(), in)
		require.NoError(t, err)
	}
	mk("started-in", d("2024-04-01"), d("2024-06-30"), "Finished Airing", false)
	mk("spans-in", d("2023-10-01"), d("2024-03-30"), "Finished Airing", true)
	mk("airing", d("2022-01-01"), nil, "Currently Airing", false)
	mk("no-end-finished", d("2022-01-01"), nil, "Finished Airing", false)
	mk("ended-before", d("2022-01-01"), d("2023-12-31"), "Finished Airing", false)
	mk("next-year", d("2025-01-01"), nil, "Currently Airing", false)
	mk("undated", nil, nil, "Currently Airing", false)
	// a link whose target is not a uuid must not break the cast
	_, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "bad", Link: "mal/bad", RecordID: "not-a-uuid"})
	require.NoError(t, err)

	got, err := repo.AnimeLinksForYear(ctx(), 2024)
	require.NoError(t, err)
	assert.Equal(t, []string{"mal/airing", "mal/spans-in", "mal/started-in"}, got, "ordered by start date")

	none, err := repo.AnimeLinksForYear(ctx(), 1990)
	require.NoError(t, err)
	assert.Equal(t, []string{}, none)
}

func TestWorkUpsert(t *testing.T) {
	reset(t)
	repo := work.NewWorkRepository(database)
	w, err := repo.Upsert(ctx(), &work.Work{
		MalID:   ptr(11),
		TitleEn: ptr("Hellsing"),
		Volumes: ptr(10),
		Score:   ptr(8.5),
		Authors: types.JSONList{"Hirano, Kouta", " add some", "None found", "Hirano, Kouta"},
	})
	require.NoError(t, err)
	assert.Equal(t, work.TypeManga, *w.Type)
	assert.Equal(t, "hellsing", *w.URLSlug)
	assert.Equal(t, types.JSONList{"Hirano, Kouta"}, w.Authors)
	assert.Equal(t, "[]", *rawString(t, `SELECT title_synonyms FROM work WHERE id = ?`, w.ID), "absent list inserted as []")
	tick()

	// pointer-to-zero is written (only nil is skipped); absent fields kept
	w2, err := repo.Upsert(ctx(), &work.Work{MalID: ptr(11), Volumes: ptr(0), Synopsis: ptr(""), TitleSynonyms: types.JSONList{"Unknown"}})
	require.NoError(t, err)
	assert.Equal(t, w.ID, w2.ID)
	assert.Equal(t, 0, *w2.Volumes)
	assert.Equal(t, "", *w2.Synopsis)
	assert.Equal(t, 8.5, *w2.Score)
	assert.Equal(t, "Hellsing", *w2.TitleEn)
	assert.Equal(t, types.JSONList{"Hirano, Kouta"}, w2.Authors)
	assert.Equal(t, types.JSONList{}, w2.TitleSynonyms)
	assert.True(t, w2.UpdatedAt.After(w.UpdatedAt))

	// no mal id: always a new row
	a, err := repo.Upsert(ctx(), &work.Work{TitleEn: ptr("Hellsing"), PublishedFrom: ptr(time.Date(1997, 5, 1, 0, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	assert.NotEqual(t, w.ID, a.ID)
	assert.Equal(t, "hellsing-1997", *a.URLSlug)

	got, err := repo.FindByMalID(ctx(), 11)
	require.NoError(t, err)
	assert.Equal(t, w.ID, got.ID)
	got, err = repo.FindByID(ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, a.ID, got.ID)
	missing, err := repo.FindByMalID(ctx(), 999)
	require.NoError(t, err)
	assert.Nil(t, missing)
	all, err := repo.FindAllByType(ctx(), work.TypeManga)
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

func TestEpisodeUpsert(t *testing.T) {
	reset(t)
	repo := anime_episode.NewAnimeEpisodeRepository(database)
	e, err := repo.Upsert(ctx(), &anime_episode.AnimeEpisode{AnimeID: "a1", Episode: 1, TitleEn: ptr("Asteroid Blues"), Synopsis: ptr("s")})
	require.NoError(t, err)
	e2, err := repo.Upsert(ctx(), &anime_episode.AnimeEpisode{AnimeID: "a1", Episode: 1, TitleJp: ptr("アステロイド"), Synopsis: ptr("")})
	require.NoError(t, err)
	assert.Equal(t, e.ID, e2.ID)
	assert.Equal(t, "Asteroid Blues", *e2.TitleEn, "nil leaves the stored value")
	assert.Equal(t, "", *e2.Synopsis, "a given empty string is written")
	_, err = repo.Upsert(ctx(), &anime_episode.AnimeEpisode{AnimeID: "a1", Episode: 2})
	require.NoError(t, err)
	_, err = repo.Upsert(ctx(), &anime_episode.AnimeEpisode{AnimeID: "a2", Episode: 1})
	require.NoError(t, err)
	require.NoError(t, repo.DeleteByAnimeID(ctx(), "a1"))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_episodes`))
}

func TestSeasonUpsert(t *testing.T) {
	reset(t)
	a, _ := anime.NewAnimeRepository(database).Upsert(ctx(), &anime.Anime{TitleEn: ptr("S")})
	repo := anime_season.NewAnimeSeasonRepository(database)
	s, err := repo.Upsert(ctx(), &anime_season.AnimeSeason{AnimeID: a.ID, Season: "SPRING_2024", EpisodeCount: ptr(12)})
	require.NoError(t, err)
	assert.Equal(t, anime_season.StatusUnknown, s.Status, "column default")
	tick()
	s2, err := repo.Upsert(ctx(), &anime_season.AnimeSeason{AnimeID: a.ID, Season: "SPRING_2024", Status: anime_season.StatusNew, EpisodeCount: ptr(0)})
	require.NoError(t, err)
	assert.Equal(t, s.ID, s2.ID)
	assert.Equal(t, anime_season.StatusNew, s2.Status)
	assert.Equal(t, 12, *s2.EpisodeCount, "0 is falsy")
	assert.True(t, s2.UpdatedAt.After(s.UpdatedAt))
	s3, err := repo.Upsert(ctx(), &anime_season.AnimeSeason{AnimeID: a.ID, Season: "SUMMER_2024"})
	require.NoError(t, err)
	assert.NotEqual(t, s.ID, s3.ID)
}

func TestStaffAndLinks(t *testing.T) {
	reset(t)
	staff := anime_staff.NewAnimeStaffRepository(database)
	s, err := staff.Upsert(ctx(), &anime_staff.AnimeStaff{GivenName: "Kouichi", FamilyName: "Yamadera", Language: ptr("Japanese")})
	require.NoError(t, err)
	tick()
	// nothing changed: TypeORM's save writes nothing and updated_at stays
	same, err := staff.Upsert(ctx(), &anime_staff.AnimeStaff{GivenName: "Kouichi", FamilyName: "Yamadera", Language: ptr("Japanese")})
	require.NoError(t, err)
	assert.Equal(t, s.ID, same.ID)
	assert.True(t, same.UpdatedAt.Equal(s.UpdatedAt))
	tick()
	changed, err := staff.Upsert(ctx(), &anime_staff.AnimeStaff{GivenName: "Kouichi", FamilyName: "Yamadera", BloodType: ptr("O")})
	require.NoError(t, err)
	assert.Equal(t, "Japanese", *changed.Language)
	assert.Equal(t, "O", *changed.BloodType)
	assert.True(t, changed.UpdatedAt.After(s.UpdatedAt))

	csl := anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(database)
	l1, err := csl.Upsert(ctx(), &anime_character_staff_link.AnimeCharacterStaffLink{CharacterID: "c", StaffID: s.ID, CharacterName: "Spike", StaffGivenName: "Kouichi", StaffFamilyName: "Yamadera"})
	require.NoError(t, err)
	l2, err := csl.Upsert(ctx(), &anime_character_staff_link.AnimeCharacterStaffLink{CharacterID: "c", StaffID: s.ID, CharacterName: "Spike Spiegel", StaffGivenName: "Kouichi", StaffFamilyName: "Yamadera"})
	require.NoError(t, err)
	assert.Equal(t, l1.ID, l2.ID)
	assert.Equal(t, "Spike Spiegel", l2.CharacterName)

	cal := anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(database)
	a1, err := cal.Upsert(ctx(), &anime_character_anime_link.AnimeCharacterAnimeLink{AnimeID: "a", CharacterID: "c", CharacterName: "Spike", Role: "Main"})
	require.NoError(t, err)
	a2, err := cal.Upsert(ctx(), &anime_character_anime_link.AnimeCharacterAnimeLink{AnimeID: "a", CharacterID: "c", CharacterName: "Spike", Role: "Supporting"})
	require.NoError(t, err)
	assert.Equal(t, a1.ID, a2.ID)
	assert.Equal(t, "Supporting", a2.Role)
	_, err = cal.Upsert(ctx(), &anime_character_anime_link.AnimeCharacterAnimeLink{AnimeID: "a", CharacterID: "d", CharacterName: "Jet", Role: "Main"})
	require.NoError(t, err)
	require.NoError(t, cal.RemoveLink(ctx(), "a", "c"))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_character_anime_link`))

	wcl := work_character_link.NewWorkCharacterLinkRepository(database)
	w1, err := wcl.Upsert(ctx(), &work_character_link.WorkCharacterLink{WorkID: "w", CharacterID: "c", CharacterName: "Alucard", Role: "Main"})
	require.NoError(t, err)
	w2, err := wcl.Upsert(ctx(), &work_character_link.WorkCharacterLink{WorkID: "w", CharacterID: "c", CharacterName: "Alucard", Role: "Supporting"})
	require.NoError(t, err)
	assert.Equal(t, w1.ID, w2.ID)
	assert.Equal(t, "Supporting", w2.Role)
}

func TestCharacterLegacyUpsert(t *testing.T) {
	reset(t)
	repo := anime_character.NewAnimeCharacterRepository(database)
	c, err := repo.Upsert(ctx(), &anime_character.AnimeCharacter{AnimeID: ptr("a"), Name: "Alucard", Role: "Main", Image: ptr("img")})
	require.NoError(t, err)
	c2, err := repo.Upsert(ctx(), &anime_character.AnimeCharacter{AnimeID: ptr("a"), Name: "Alucard", Role: "Main", Summary: ptr("vampire")})
	require.NoError(t, err)
	assert.Equal(t, c.ID, c2.ID)
	assert.Equal(t, "img", *c2.Image)
	assert.Equal(t, "vampire", *c2.Summary)
	other, err := repo.Upsert(ctx(), &anime_character.AnimeCharacter{AnimeID: ptr("b"), Name: "Alucard", Role: "Main"})
	require.NoError(t, err)
	assert.NotEqual(t, c.ID, other.ID)
}

func TestCharacterByMalID(t *testing.T) {
	reset(t)
	repo := anime_character.NewAnimeCharacterRepository(database)

	c, err := repo.UpsertByMalCharacterID(ctx(), 1, &anime_character.AnimeCharacter{Name: "Alucard", Image: ptr("i1")}, &anime_character.AnimeCharacter{Role: "Main"})
	require.NoError(t, err)
	assert.Equal(t, 1, *c.MalCharacterID)
	assert.Nil(t, c.AnimeID)
	assert.Equal(t, "Main", c.Role)

	// identity updates, onInsert ignored on an existing row
	c2, err := repo.UpsertByMalCharacterID(ctx(), 1, &anime_character.AnimeCharacter{Name: "Alucard", Image: ptr("i2")}, &anime_character.AnimeCharacter{Role: "Supporting", AnimeID: ptr("x")})
	require.NoError(t, err)
	assert.Equal(t, c.ID, c2.ID)
	assert.Equal(t, "i2", *c2.Image)
	assert.Equal(t, "Main", c2.Role)
	assert.Nil(t, c2.AnimeID)

	// concurrent first sightings converge on one row
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.UpsertByMalCharacterID(ctx(), 2, &anime_character.AnimeCharacter{Name: "Seras"}, &anime_character.AnimeCharacter{Role: "Main"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_character WHERE mal_character_id = 2`))

	require.NoError(t, repo.UpdateProfile(ctx(), 1, anime_character.Profile{Title: ptr("アーカード"), Summary: nil}))
	got, err := repo.FindByMalCharacterID(ctx(), 1)
	require.NoError(t, err)
	assert.Equal(t, "アーカード", *got.Title)
	assert.Equal(t, "i2", *got.Image)
	require.NoError(t, repo.UpdateProfile(ctx(), 1, anime_character.Profile{}), "nothing to write is not an error")
	none, err := repo.FindByMalCharacterID(ctx(), 404)
	require.NoError(t, err)
	assert.Nil(t, none)
}

func TestResolveCanonical(t *testing.T) {
	reset(t)
	repo := anime_character.NewAnimeCharacterRepository(database)
	legacy := func(anime, name string) *anime_character.AnimeCharacter {
		c, err := repo.Upsert(ctx(), &anime_character.AnimeCharacter{AnimeID: ptr(anime), Name: name, Role: "Main", Image: ptr("img-" + name)})
		require.NoError(t, err)
		return c
	}

	// no MAL id: the legacy row
	l := legacy("a", "Alucard")
	got, err := repo.ResolveCanonical(ctx(), l, nil)
	require.NoError(t, err)
	assert.Equal(t, l.ID, got.ID)

	// first sighting: the legacy row is promoted
	got, err = repo.ResolveCanonical(ctx(), l, ptr(10))
	require.NoError(t, err)
	assert.Equal(t, l.ID, got.ID)
	assert.Equal(t, 10, *got.MalCharacterID)

	// already holds it: returned as is
	got2, err := repo.ResolveCanonical(ctx(), got, ptr(10))
	require.NoError(t, err)
	assert.Equal(t, got.ID, got2.ID)

	// another anime's legacy row for the same character: the canonical row
	l2 := legacy("b", "Alucard")
	got, err = repo.ResolveCanonical(ctx(), l2, ptr(10))
	require.NoError(t, err)
	assert.Equal(t, l.ID, got.ID)
	assert.Nil(t, rawString(t, `SELECT mal_character_id::text FROM anime_character WHERE id = ?`, l2.ID))

	// legacy row holds a different MAL id: a new row seeded from it
	l3 := legacy("c", "Integra")
	l3, err = repo.ResolveCanonical(ctx(), l3, ptr(20))
	require.NoError(t, err)
	got, err = repo.ResolveCanonical(ctx(), l3, ptr(21))
	require.NoError(t, err)
	assert.NotEqual(t, l3.ID, got.ID)
	assert.Equal(t, 21, *got.MalCharacterID)
	assert.Equal(t, "Integra", got.Name)
	assert.Equal(t, "c", *got.AnimeID)
	assert.Equal(t, "img-Integra", *got.Image)
	assert.Equal(t, 20, *l3.MalCharacterID)
}
