// Package anime is the business logic over the anime, episode, character,
// staff and season tables.
package anime

import (
	"context"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
)

// How UpsertFromMyAnimeList found its row.
const (
	MatchedByExternalID = "external_id"
	MatchedByLink       = "myanimelist_link"
	MatchedByMalID      = "mal_id"
	MatchedByTitle      = "title"
	MatchedByNone       = "created"
)

// MalUpsert is what UpsertFromMyAnimeList wrote.
type MalUpsert struct {
	Anime *animerepo.Anime
	// Created: the row did not exist before (inserted, or a deleted row's id
	// re-inserted because a link still named it).
	Created bool
	// Revived: Created by re-inserting a deleted row's id that a link
	// still names. Dropping such a row leaves the links alone.
	Revived   bool
	MatchedBy string
	// RepointedFrom is the other live row the MAL link named before it was
	// pointed at this one (external_id matched this one); "" when the link
	// was new, unresolved, dangling or already here. Two live rows for one
	// MAL id are a duplicate for deduplicate or an admin.
	RepointedFrom string
	// PreviousMalID is a matched row's mal_id before this write (nil when
	// it had none, or the row is new), so a caller can put it back.
	PreviousMalID *int
}

// Integrity is the validate command's report.
type Integrity struct {
	Total    int64
	Linked   int64
	Orphaned []animerepo.Anime
}

// AnimeServiceImpl is what the scrape handlers and commands use.
type AnimeServiceImpl interface {
	// UpsertWithMyAnimeListLink is UpsertFromMyAnimeList writing every column
	// (nothing skipped), returning just the row. malURL is required.
	UpsertWithMyAnimeListLink(ctx context.Context, in *animerepo.Anime, malURL, name string) (*animerepo.Anime, error)
	// UpsertFromMyAnimeList is the MAL scrape's write: it matches the row by
	// id (external_id, the MAL link, mal_id) before it ever matches by title,
	// leaves skipOnUpdate columns out of a write to an existing row, and says
	// how the row was found. See the implementation for the order.
	UpsertFromMyAnimeList(ctx context.Context, in *animerepo.Anime, malURL, name string, skipOnUpdate []string) (*MalUpsert, error)
	// SetSourceWork points an anime at the work it adapts (one column).
	SetSourceWork(ctx context.Context, animeID, workID string) error
	// Source is what MAL says the anime adapts ("Manga", "Original"), or "".
	Source(ctx context.Context, animeID string) (string, error)

	UpsertEpisode(ctx context.Context, animeID string, ep *anime_episode.AnimeEpisode) (*anime_episode.AnimeEpisode, error)
	// UpsertCharacter is the legacy per-anime character row, keyed on
	// (anime_id, name).
	UpsertCharacter(ctx context.Context, animeID string, c *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error)
	// LinkCharacterToAnime resolves the legacy row to the shared character
	// for malCharacterID (promoting it if first seen), links the anime to it
	// with role, and drops the anime's link to the legacy row if they differ.
	LinkCharacterToAnime(ctx context.Context, animeID string, legacy *anime_character.AnimeCharacter, malCharacterID *int, role string) (*anime_character.AnimeCharacter, error)
	// UpsertCharacterByMalID: see anime_character.Repository.
	UpsertCharacterByMalID(ctx context.Context, malCharacterID int, identity, onInsert *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error)
	UpdateCharacterProfile(ctx context.Context, malCharacterID int, p anime_character.Profile) error
	UpsertStaff(ctx context.Context, s *anime_staff.AnimeStaff) (*anime_staff.AnimeStaff, error)
	LinkCharacterToStaff(ctx context.Context, characterID, staffID, characterName, staffGivenName, staffFamilyName string) error
	// AddSeason records that an anime aired in season (e.g. SUMMER_2025).
	AddSeason(ctx context.Context, animeID, season string, status anime_season.Status) error

	// FindByID is the anime, or nil.
	FindByID(ctx context.Context, id string) (*animerepo.Anime, error)
	// FindByMalID is the oldest anime whose mal_id is malID, or nil.
	FindByMalID(ctx context.Context, malID int) (*animerepo.Anime, error)
	// Create inserts a new anime with a fresh id. Unlike the upserts it never
	// matches an existing row by title: the catalog merge matches by id only.
	Create(ctx context.Context, in *animerepo.Anime) (*animerepo.Anime, error)
	// UpdateFields sets exactly cols (column name to value) on the anime.
	UpdateFields(ctx context.Context, id string, cols map[string]any) error
	// RestoreMalID puts back the mal_id an anime had before a scrape wrote
	// malID to it (prev; nil for none), only while it is still malID.
	RestoreMalID(ctx context.Context, id string, malID int, prev *int) (bool, error)
	// DeleteCreated removes a row the scrape just created with a fresh id:
	// links naming it are detached (record_id / anime_id cleared where
	// they are id, kept as unresolved URLs), then the row is deleted. A
	// revived row (MalUpsert.Revived) is removed with Delete instead.
	DeleteCreated(ctx context.Context, id string) error
	// WithGenresAfter pages through anime that have stored genres, by id:
	// up to limit rows after afterID ("" for the first page). Only ID,
	// TitleEn, TitleJp and Genres are filled in.
	WithGenresAfter(ctx context.Context, afterID string, limit int) ([]animerepo.Anime, error)

	Duplicates(ctx context.Context) ([]animerepo.Anime, error)
	Delete(ctx context.Context, id string) error
	DeleteEpisodes(ctx context.Context, animeID string) error
	ValidateIntegrity(ctx context.Context) (*Integrity, error)
}
