//go:build integration

package dbtest

import (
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
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	animeservice "github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/deduplicate"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	workservice "github.com/weeb-vip/anime-scraper-go/internal/services/work"
)

func newAnimeService() animeservice.AnimeServiceImpl {
	return animeservice.NewAnimeService(
		anime.NewAnimeRepository(database),
		anime_episode.NewAnimeEpisodeRepository(database),
		anime_character.NewAnimeCharacterRepository(database),
		anime_staff.NewAnimeStaffRepository(database),
		anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(database),
		anime_season.NewAnimeSeasonRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database),
		anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(database),
		external_id.NewExternalIDRepository(database),
		animeservice.TxOn(database),
	)
}

func TestUpsertWithMyAnimeListLink(t *testing.T) {
	reset(t)
	svc := newAnimeService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	url := "https://myanimelist.net/anime/1/Cowboy_Bebop"

	_, err := svc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{TitleEn: ptr("x")}, "", "x")
	assert.Error(t, err)

	a, err := svc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{TitleEn: ptr("Cowboy Bebop")}, url, "Cowboy Bebop")
	require.NoError(t, err)
	assert.Equal(t, 1, *a.MalID)
	r, err := linkSvc.Resolve(ctx(), url)
	require.NoError(t, err)
	assert.Equal(t, a.ID, r.RecordID)

	// link already resolves: that anime is updated by id even though the
	// titles no longer match anything
	b, err := svc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{TitleEn: ptr("Cowboy Bebop (renamed)")}, url, "Cowboy Bebop")
	require.NoError(t, err)
	assert.Equal(t, a.ID, b.ID)
	assert.Equal(t, "Cowboy Bebop (renamed)", *b.TitleEn)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))

	// a link recorded unresolved (e.g. a relation) gets pointed at the anime
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Trigun", Link: "https://myanimelist.net/anime/6/Trigun", Type: linkrepo.RecordAnime})
	require.NoError(t, err)
	tr, err := svc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{TitleEn: ptr("Trigun")}, "https://myanimelist.net/anime/6/Trigun", "Trigun")
	require.NoError(t, err)
	assert.Equal(t, 6, *tr.MalID)
	r, err = linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/6/Trigun")
	require.NoError(t, err)
	assert.Equal(t, tr.ID, r.RecordID)

	urls, err := linkSvc.AnimeURLs(ctx(), false, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{url, "https://myanimelist.net/anime/6/Trigun"}, urls)
	urls, err = linkSvc.AnimeURLs(ctx(), true, 1)
	require.NoError(t, err)
	assert.Len(t, urls, 2)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Hellsing", Link: "https://myanimelist.net/manga/1", Type: linkrepo.RecordManga})
	require.NoError(t, err)
	manga, err := linkSvc.MangaURLs(ctx())
	require.NoError(t, err)
	assert.Equal(t, []string{"https://myanimelist.net/manga/1"}, manga)
}

func TestLinkCharacterToAnime(t *testing.T) {
	reset(t)
	svc := newAnimeService()

	// anime A promotes its legacy row
	la, err := svc.UpsertCharacter(ctx(), "A", &anime_character.AnimeCharacter{Name: "Alucard", Role: "Main"})
	require.NoError(t, err)
	ca, err := svc.LinkCharacterToAnime(ctx(), "A", la, ptr(10), "")
	require.NoError(t, err)
	assert.Equal(t, la.ID, ca.ID)
	assert.Equal(t, "Unknown", *rawString(t, `SELECT role FROM anime_character_anime_link WHERE anime_id = 'A'`))

	// anime B: its legacy row (and the link the migration seeded to it)
	// resolve to A's canonical row; the seeded link is dropped
	lb, err := svc.UpsertCharacter(ctx(), "B", &anime_character.AnimeCharacter{Name: "Alucard", Role: "Main"})
	require.NoError(t, err)
	require.NoError(t, database.DB.Exec(`INSERT INTO anime_character_anime_link (anime_id, character_id, character_name, role) VALUES ('B', ?, 'Alucard', 'Main')`, lb.ID).Error)
	cb, err := svc.LinkCharacterToAnime(ctx(), "B", lb, ptr(10), "Supporting")
	require.NoError(t, err)
	assert.Equal(t, la.ID, cb.ID)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_character_anime_link WHERE anime_id = 'B'`))
	assert.Equal(t, la.ID, *rawString(t, `SELECT character_id FROM anime_character_anime_link WHERE anime_id = 'B'`))

	require.NoError(t, svc.LinkCharacterToStaff(ctx(), la.ID, "s1", "Alucard", "Jouji", "Nakata"))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_character_staff_link`))

	// seasons: the FK to anime is enforced; status defaults to unknown
	assert.Error(t, svc.AddSeason(ctx(), "00000000-0000-0000-0000-000000000000", "SPRING_2024", ""))
	a, err := anime.NewAnimeRepository(database).Upsert(ctx(), &anime.Anime{TitleEn: ptr("S")})
	require.NoError(t, err)
	require.NoError(t, svc.AddSeason(ctx(), a.ID, "SPRING_2024", ""))
	require.NoError(t, svc.AddSeason(ctx(), a.ID, "SPRING_2024", anime_season.StatusFinal))
	assert.Equal(t, "final", *rawString(t, `SELECT status::text FROM anime_seasons WHERE anime_id = ?`, a.ID))
}

func TestWorkService(t *testing.T) {
	reset(t)
	svc := workservice.NewWorkService(work.NewWorkRepository(database), work_character_link.NewWorkCharacterLinkRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database), external_id.NewExternalIDRepository(database))
	w, err := svc.Upsert(ctx(), &work.Work{MalID: ptr(1), TitleRomaji: ptr("Berserk")})
	require.NoError(t, err)
	assert.Equal(t, "berserk", *w.URLSlug, "romaji feeds the slug")
	require.NoError(t, svc.LinkCharacter(ctx(), w.ID, "c", "Guts", ""))
	assert.Equal(t, "Unknown", *rawString(t, `SELECT role FROM work_character_link`))
	got, err := svc.FindByMalID(ctx(), 1)
	require.NoError(t, err)
	assert.Equal(t, w.ID, got.ID)
}

func TestDeduplicate(t *testing.T) {
	reset(t)
	svc := newAnimeService()
	repo := anime.NewAnimeRepository(database)
	d := func(y int) *time.Time { v := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC); return &v }
	late, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Dup"), TitleJp: ptr("late"), StartDate: d(2010)})
	undated, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Dup"), TitleJp: ptr("undated")})
	early, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Dup"), TitleJp: ptr("early"), StartDate: d(2001)})
	keep, _ := repo.Upsert(ctx(), &anime.Anime{TitleEn: ptr("Solo")})
	for _, id := range []string{early.ID, late.ID, keep.ID} {
		_, err := svc.UpsertEpisode(ctx(), id, &anime_episode.AnimeEpisode{Episode: 1})
		require.NoError(t, err)
	}

	require.NoError(t, deduplicate.NewDeduplicateService(svc, nil).Deduplicate(ctx()))

	var ids []string
	require.NoError(t, database.DB.Raw(`SELECT id FROM anime`).Scan(&ids).Error)
	assert.ElementsMatch(t, []string{early.ID, keep.ID}, ids)
	_ = undated
	_ = late
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM anime_episodes WHERE anime_id = ?`, early.ID), "kept anime's episodes cleared")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime_episodes WHERE anime_id = ?`, keep.ID))
}

func TestValidateIntegrity(t *testing.T) {
	reset(t)
	svc := newAnimeService()
	_, err := svc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{TitleEn: ptr("Linked")}, "https://myanimelist.net/anime/1", "Linked")
	require.NoError(t, err)
	_, err = anime.NewAnimeRepository(database).Upsert(ctx(), &anime.Anime{TitleEn: ptr("Orphan")})
	require.NoError(t, err)
	got, err := svc.ValidateIntegrity(ctx())
	require.NoError(t, err)
	assert.Equal(t, int64(2), got.Total)
	assert.Equal(t, int64(1), got.Linked)
	require.Len(t, got.Orphaned, 1)
	assert.Equal(t, "Orphan", *got.Orphaned[0].TitleEn)
}
