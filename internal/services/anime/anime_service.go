package anime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"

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
	// ExternalIDs is the catalog's external_id, read to match a MAL scrape
	// by id. Nil skips that step.
	ExternalIDs external_id.Repository
	// Tx runs multi-table writes (DeleteCreated) in one transaction. Nil
	// runs them on Anime and Links without one.
	Tx Tx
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
	externalIDs external_id.Repository,
	tx Tx,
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
		ExternalIDs:        externalIDs,
		Tx:                 tx,
	}
}

var malAnimeID = regexp.MustCompile(`/anime/(\d+)`)

// UpsertWithMyAnimeListLink is UpsertFromMyAnimeList writing every column.
func (s *AnimeService) UpsertWithMyAnimeListLink(ctx context.Context, in *animerepo.Anime, malURL, name string) (*animerepo.Anime, error) {
	res, err := s.UpsertFromMyAnimeList(ctx, in, malURL, name, nil)
	if err != nil {
		return nil, err
	}
	return res.Anime, nil
}

// UpsertFromMyAnimeList ports upsertAnimeWithMyAnimeListLink, matching by id
// before title. The row is, in order:
//
//  1. the one external_id holds for the MAL id (the catalog matched it);
//  2. the one the MAL link resolves to: the URL as given, then the oldest
//     recorded link for the same MAL id (any slug form) whose row exists
//     (linkrepo.FirstLive);
//  3. the oldest anime with that mal_id;
//  4. the id a link still names for a row since deleted: re-inserted with
//     that id, as the Node scraper did;
//  5. only when nothing above exists, the Node scraper's title match,
//     restricted to rows nothing identifies (no mal_id, no external_id, no
//     link): rows written before MAL ids were kept;
//  6. otherwise a new row.
//
// Steps 2 and 3 are the order the catalog matcher resolves a MAL id in
// (catalog.ServiceMedia.FindByMalID, which has no exact URL and so starts at
// FirstLive), so a scrape and a sync agree on the row when duplicates share
// a mal_id. A link id that is not a uuid (legacy rows)
// names no row.
//
// skipOnUpdate columns are not written to a row that already exists (the
// caller merges them by precedence); a new row gets every column. The MAL
// link (keyed on its URL only) is then pointed at the row; when it pointed
// at another live row, RepointedFrom says which.
func (s *AnimeService) UpsertFromMyAnimeList(ctx context.Context, in *animerepo.Anime, malURL, name string, skipOnUpdate []string) (*MalUpsert, error) {
	if malURL == "" {
		return nil, errors.New("MyAnimeList URL is required for all anime entries")
	}
	data := *in
	data.ID = ""
	malID := 0
	if m := malAnimeID.FindStringSubmatch(malURL); m != nil {
		if id, err := strconv.Atoi(m[1]); err == nil {
			malID = id
			data.MalID = &id
		}
	}

	m, err := s.matchMyAnimeList(ctx, malID, malURL, &data)
	if err != nil {
		return nil, err
	}

	var saved *animerepo.Anime
	var previousMalID *int
	if m.id != "" && m.created {
		// A deleted row's id, re-inserted: insert only, so Created means
		// this call made it. Another worker revived it first: then it is
		// the match, updated like any other.
		data.ID = m.id
		saved, err = s.Anime.InsertAt(ctx, &data)
		if errors.Is(err, animerepo.ErrIDTaken) {
			if m.row, err = s.Anime.FindByID(ctx, m.id); err != nil {
				return nil, err
			}
			if m.row == nil {
				// Taken and gone again: fail the item (the crawler retries
				// it) rather than write a row nobody can say who made.
				return nil, fmt.Errorf("anime %s was revived and deleted again while the scrape of %s revived it", m.id, malURL)
			}
			m.created = false
		} else if err != nil {
			return nil, err
		}
	}
	switch {
	case m.created:
		// inserted above
	case m.id != "" && !m.created:
		// The row as matching loaded it, before this write.
		if m.row != nil {
			previousMalID = m.row.MalID
		}
		data.ID = m.id
		saved, err = s.Anime.Upsert(ctx, &data, skipOnUpdate...)
	default:
		saved, err = s.Anime.Insert(ctx, &data)
	}
	if err != nil {
		return nil, err
	}
	res := &MalUpsert{Anime: saved, Created: m.created || m.id == "", Revived: m.created, MatchedBy: m.by, PreviousMalID: previousMalID}

	if m.linkRecordID == saved.ID && (m.linkAnimeID == "" || m.linkAnimeID == saved.ID) {
		// Already resolves here, record_id and anime_id both. A legacy
		// link whose record_id is empty or not a uuid (RowTarget fell back
		// to anime_id), or whose anime_id names another row, is rewritten
		// below, so every reader of the link agrees.
		return res, nil
	}
	_, previous, err := s.Links.UpsertByLink(ctx, linkrepo.UpsertInput{
		Name:    name,
		Link:    malURL,
		Type:    linkrepo.RecordAnime,
		AnimeID: saved.ID,
	})
	if err != nil {
		return nil, err
	}
	// The link updated (the exact URL, or an older slug form moved to it)
	// named another row that still exists: report it.
	if previous != "" && previous != saved.ID {
		alive, err := s.exists(ctx, previous)
		if err != nil {
			return nil, err
		}
		if alive {
			res.RepointedFrom = previous
		}
	}
	return res, nil
}

type malMatch struct {
	id, by  string
	created bool
	// linkTarget is the row the exact link names ("" for none, or an id
	// that is not a uuid); linkAlive says that row exists.
	linkTarget string
	linkAlive  bool
	// linkRecordID and linkAnimeID are the exact link's ids as stored.
	linkRecordID, linkAnimeID string
	// row is the matched row as loaded while matching (nil when created).
	row *animerepo.Anime
}

func (s *AnimeService) matchMyAnimeList(ctx context.Context, malID int, malURL string, data *animerepo.Anime) (malMatch, error) {
	m, err := s.matchRow(ctx, malID, malURL, data)
	if err == nil && m.id != "" && !m.created && m.row == nil {
		m.row = m.seen[m.id]
	}
	return m.malMatch, err
}

// loadedMatch is a malMatch with every row loaded on the way, by id.
type loadedMatch struct {
	malMatch
	seen map[string]*animerepo.Anime
}

func (s *AnimeService) matchRow(ctx context.Context, malID int, malURL string, data *animerepo.Anime) (loadedMatch, error) {
	lm := loadedMatch{seen: map[string]*animerepo.Anime{}}
	m := &lm.malMatch
	// exists, keeping what it loaded.
	exists := func(ctx context.Context, id string) (bool, error) {
		if !linkrepo.IsRowID(id) {
			return false, nil
		}
		a, err := s.Anime.FindByID(ctx, id)
		if a != nil {
			lm.seen[id] = a
		}
		return a != nil, err
	}

	if malID != 0 && s.ExternalIDs != nil {
		e, err := s.ExternalIDs.Find(ctx, "anime", "myanimelist", strconv.Itoa(malID))
		if err != nil {
			return lm, err
		}
		if e != nil {
			ok, err := exists(ctx, e.MediaID)
			if err != nil {
				return lm, err
			}
			if ok {
				m.id, m.by = e.MediaID, MatchedByExternalID
			}
		}
	}

	link, err := s.Links.FindByLink(ctx, malURL)
	if err != nil {
		return lm, err
	}
	m.linkTarget = link.RowTarget()
	if link != nil && link.RecordID != nil {
		m.linkRecordID = *link.RecordID
	}
	if link != nil && link.AnimeID != nil {
		m.linkAnimeID = *link.AnimeID
	}
	if m.linkTarget != "" {
		if m.linkAlive, err = exists(ctx, m.linkTarget); err != nil {
			return lm, err
		}
	}
	if m.id != "" {
		return lm, nil
	}
	if m.linkAlive {
		m.id, m.by = m.linkTarget, MatchedByLink
		return lm, nil
	}
	if malID != 0 {
		id, err := linkrepo.FirstLive(ctx, s.Links, linkrepo.RecordAnime, malID, exists)
		if err != nil {
			return lm, err
		}
		if id != "" {
			m.id, m.by = id, MatchedByLink
			return lm, nil
		}
		a, err := s.Anime.FindByMalID(ctx, malID)
		if err != nil {
			return lm, err
		}
		if a != nil {
			m.id, m.by, m.row = a.ID, MatchedByMalID, a
			return lm, nil
		}
	}
	if m.linkTarget != "" {
		m.id, m.by, m.created = m.linkTarget, MatchedByLink, true
		return lm, nil
	}
	a, err := s.Anime.FindUnclaimedByTitle(ctx, data.TitleEn, data.TitleJp)
	if err != nil {
		return lm, err
	}
	if a != nil {
		m.id, m.by, m.row = a.ID, MatchedByTitle, a
		return lm, nil
	}
	m.by = MatchedByNone
	return lm, nil
}

// exists says id names an anime; an id that is not a uuid names none.
// It is a linkrepo.Alive.
func (s *AnimeService) exists(ctx context.Context, id string) (bool, error) {
	if !linkrepo.IsRowID(id) {
		return false, nil
	}
	a, err := s.Anime.FindByID(ctx, id)
	return a != nil, err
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

func (s *AnimeService) RestoreMalID(ctx context.Context, id string, malID int, prev *int) (bool, error) {
	return s.Anime.RestoreMalID(ctx, id, malID, prev)
}

// DeleteCreated detaches the links naming the row, then deletes it, in
// one transaction when the service has one (Tx).
func (s *AnimeService) DeleteCreated(ctx context.Context, id string) error {
	run := func(a animerepo.Repository, l linkrepo.Repository) error {
		if _, err := l.Detach(ctx, id); err != nil {
			return err
		}
		return a.Delete(ctx, id)
	}
	if s.Tx == nil {
		return run(s.Anime, s.Links)
	}
	return s.Tx(ctx, run)
}

// Tx runs fn with the anime and link repositories on one transaction.
type Tx func(ctx context.Context, fn func(anime animerepo.Repository, links linkrepo.Repository) error) error

// TxOn is the Tx over database.
func TxOn(database *db.DB) Tx {
	return func(ctx context.Context, fn func(animerepo.Repository, linkrepo.Repository) error) error {
		return database.Transaction(ctx, func(tx *db.DB) error {
			return fn(animerepo.NewAnimeRepository(tx), linkrepo.NewMyanimelistLinkRepository(tx))
		})
	}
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
