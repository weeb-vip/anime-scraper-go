package anime

import (
	"context"
	"errors"
	"regexp"
	"strconv"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
)

type AnimeService struct {
	Anime              animerepo.Repository
	Episodes           anime_episode.Repository
	Characters         anime_character.Repository
	Staff              anime_staff.Repository
	CharacterStaff     anime_character_staff_link.Repository
	Seasons            anime_season.Repository
	Links              linkrepo.Repository
	CharacterAnimeLink anime_character_anime_link.Repository
}

func NewAnimeService(
	animeRepo animerepo.Repository,
	episodes anime_episode.Repository,
	characters anime_character.Repository,
	staff anime_staff.Repository,
	characterStaff anime_character_staff_link.Repository,
	seasons anime_season.Repository,
	links linkrepo.Repository,
	characterAnimeLink anime_character_anime_link.Repository,
) AnimeServiceImpl {
	return &AnimeService{
		Anime:              animeRepo,
		Episodes:           episodes,
		Characters:         characters,
		Staff:              staff,
		CharacterStaff:     characterStaff,
		Seasons:            seasons,
		Links:              links,
		CharacterAnimeLink: characterAnimeLink,
	}
}

var malAnimeID = regexp.MustCompile(`/anime/(\d+)`)

// UpsertWithMyAnimeListLink ports upsertAnimeWithMyAnimeListLink.
func (s *AnimeService) UpsertWithMyAnimeListLink(ctx context.Context, in *animerepo.Anime, malURL, name string) (*animerepo.Anime, error) {
	if malURL == "" {
		return nil, errors.New("MyAnimeList URL is required for all anime entries")
	}
	data := *in
	if m := malAnimeID.FindStringSubmatch(malURL); m != nil {
		if id, err := strconv.Atoi(m[1]); err == nil {
			data.MalID = &id
		}
	}

	existing, err := s.Links.FindByLink(ctx, malURL)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.AnimeID != nil && *existing.AnimeID != "" {
		data.ID = *existing.AnimeID
		return s.Anime.Upsert(ctx, &data)
	}

	saved, err := s.Anime.Upsert(ctx, &data)
	if err != nil {
		return nil, err
	}
	if _, err := s.Links.Upsert(ctx, linkrepo.UpsertInput{
		Name:    name,
		Link:    malURL,
		Type:    linkrepo.RecordAnime,
		AnimeID: saved.ID,
	}); err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *AnimeService) SetSourceWork(ctx context.Context, animeID, workID string) error {
	return s.Anime.SetSourceWork(ctx, animeID, workID)
}

func (s *AnimeService) Source(ctx context.Context, animeID string) (string, error) {
	return s.Anime.Source(ctx, animeID)
}

func (s *AnimeService) UpsertEpisode(ctx context.Context, animeID string, ep *anime_episode.AnimeEpisode) (*anime_episode.AnimeEpisode, error) {
	e := *ep
	e.AnimeID = animeID
	return s.Episodes.Upsert(ctx, &e)
}

func (s *AnimeService) UpsertCharacter(ctx context.Context, animeID string, c *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error) {
	ch := *c
	ch.AnimeID = &animeID
	return s.Characters.Upsert(ctx, &ch)
}

// LinkCharacterToAnime ports linkCharacterToAnime.
func (s *AnimeService) LinkCharacterToAnime(ctx context.Context, animeID string, legacy *anime_character.AnimeCharacter, malCharacterID *int, role string) (*anime_character.AnimeCharacter, error) {
	canonical, err := s.Characters.ResolveCanonical(ctx, legacy, malCharacterID)
	if err != nil {
		return nil, err
	}
	if canonical == nil {
		return nil, errors.New("character did not resolve")
	}
	name := canonical.Name
	if name == "" {
		name = legacy.Name
	}
	if role == "" {
		role = "Unknown"
	}
	if _, err := s.CharacterAnimeLink.Upsert(ctx, &anime_character_anime_link.AnimeCharacterAnimeLink{
		AnimeID:       animeID,
		CharacterID:   canonical.ID,
		CharacterName: name,
		Role:          role,
	}); err != nil {
		return nil, err
	}
	if canonical.ID != legacy.ID {
		if err := s.CharacterAnimeLink.RemoveLink(ctx, animeID, legacy.ID); err != nil {
			return nil, err
		}
	}
	return canonical, nil
}

func (s *AnimeService) UpsertCharacterByMalID(ctx context.Context, malCharacterID int, identity, onInsert *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error) {
	if identity == nil {
		identity = &anime_character.AnimeCharacter{}
	}
	if onInsert == nil {
		onInsert = &anime_character.AnimeCharacter{}
	}
	return s.Characters.UpsertByMalCharacterID(ctx, malCharacterID, identity, onInsert)
}

func (s *AnimeService) UpdateCharacterProfile(ctx context.Context, malCharacterID int, p anime_character.Profile) error {
	return s.Characters.UpdateProfile(ctx, malCharacterID, p)
}

func (s *AnimeService) UpsertStaff(ctx context.Context, st *anime_staff.AnimeStaff) (*anime_staff.AnimeStaff, error) {
	return s.Staff.Upsert(ctx, st)
}

func (s *AnimeService) LinkCharacterToStaff(ctx context.Context, characterID, staffID, characterName, staffGivenName, staffFamilyName string) error {
	_, err := s.CharacterStaff.Upsert(ctx, &anime_character_staff_link.AnimeCharacterStaffLink{
		CharacterID:     characterID,
		StaffID:         staffID,
		CharacterName:   characterName,
		StaffGivenName:  staffGivenName,
		StaffFamilyName: staffFamilyName,
	})
	return err
}

// AddSeason ports addAnimeSeason; the status defaults to unknown.
func (s *AnimeService) AddSeason(ctx context.Context, animeID, season string, status anime_season.Status) error {
	if status == "" {
		status = anime_season.StatusUnknown
	}
	_, err := s.Seasons.Upsert(ctx, &anime_season.AnimeSeason{
		AnimeID: animeID,
		Season:  season,
		Status:  status,
	})
	return err
}

func (s *AnimeService) FindByID(ctx context.Context, id string) (*animerepo.Anime, error) {
	return s.Anime.FindByID(ctx, id)
}

func (s *AnimeService) FindByMalID(ctx context.Context, malID int) (*animerepo.Anime, error) {
	return s.Anime.FindByMalID(ctx, malID)
}

func (s *AnimeService) Create(ctx context.Context, in *animerepo.Anime) (*animerepo.Anime, error) {
	return s.Anime.Insert(ctx, in)
}

func (s *AnimeService) UpdateFields(ctx context.Context, id string, cols map[string]any) error {
	return s.Anime.UpdateColumns(ctx, id, cols)
}

func (s *AnimeService) WithGenresAfter(ctx context.Context, afterID string, limit int) ([]animerepo.Anime, error) {
	return s.Anime.WithGenresAfter(ctx, afterID, limit)
}

func (s *AnimeService) Duplicates(ctx context.Context) ([]animerepo.Anime, error) {
	return s.Anime.Duplicates(ctx)
}

func (s *AnimeService) Delete(ctx context.Context, id string) error {
	return s.Anime.Delete(ctx, id)
}

func (s *AnimeService) DeleteEpisodes(ctx context.Context, animeID string) error {
	return s.Episodes.DeleteByAnimeID(ctx, animeID)
}

// ValidateIntegrity ports validateAnimeIntegrity.
func (s *AnimeService) ValidateIntegrity(ctx context.Context) (*Integrity, error) {
	total, err := s.Anime.Count(ctx)
	if err != nil {
		return nil, err
	}
	linked, err := s.Anime.LinkedCount(ctx)
	if err != nil {
		return nil, err
	}
	orphaned, err := s.Anime.Orphaned(ctx)
	if err != nil {
		return nil, err
	}
	return &Integrity{Total: total, Linked: linked, Orphaned: orphaned}, nil
}
