package work

import (
	"context"
	"errors"
	"strconv"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

type WorkService struct {
	Works          workrepo.Repository
	CharacterLinks work_character_link.Repository
	// Links and ExternalIDs are read to match a MAL scrape by id; nil skips
	// that step.
	Links       linkrepo.Repository
	ExternalIDs external_id.Repository
}

func NewWorkService(works workrepo.Repository, characterLinks work_character_link.Repository, links linkrepo.Repository, externalIDs external_id.Repository) WorkServiceImpl {
	return &WorkService{Works: works, CharacterLinks: characterLinks, Links: links, ExternalIDs: externalIDs}
}

// UpsertFromMyAnimeList finds the work by id, in the order the anime side
// uses: external_id for the MAL id, the recorded manga link (the URL as
// given, then any link for the same MAL id), then mal_id. Works were never
// matched by title, and are not now. skipOnUpdate columns are not written to
// an existing work; a new one gets every column.
//
// work.mal_id is unique. When the work matched (by external_id or link) is
// not the one already holding the MAL id -- AniList created a work without
// a mal_id before the MAL scrape's older row was linked to it -- mal_id is
// left where it is and MalIDHeldBy names the holder: the scrape still
// updates the matched work, every run, rather than failing on the index.
func (s *WorkService) UpsertFromMyAnimeList(ctx context.Context, w *workrepo.Work, malURL string, skipOnUpdate []string) (*WorkUpsert, error) {
	data := *w
	data.ID = ""
	id, by, row, err := s.matchMyAnimeList(ctx, data.MalID, malURL)
	if err != nil {
		return nil, err
	}
	if id == "" {
		// Insert only: Created must mean this call made the row (a caller
		// may delete it). Lists are cleaned as Upsert cleans them.
		ins := data
		if ins.Authors != nil {
			ins.Authors = types.JSONList(types.CleanScrapedList(ins.Authors))
		}
		if ins.TitleSynonyms != nil {
			ins.TitleSynonyms = types.JSONList(types.CleanScrapedList(ins.TitleSynonyms))
		}
		saved, err := s.Works.Insert(ctx, &ins)
		if err == nil {
			return &WorkUpsert{Work: saved, Created: true, MatchedBy: MatchedByNone}, nil
		}
		if !errors.Is(err, workrepo.ErrMalIDTaken) || data.MalID == nil {
			return nil, err
		}
		// Another worker inserted this mal_id since the match: that work
		// is the match, updated like any other.
		holder, ferr := s.Works.FindByMalID(ctx, *data.MalID)
		if ferr != nil {
			return nil, ferr
		}
		if holder == nil {
			return nil, err
		}
		id, by, row = holder.ID, MatchedByMalID, holder
	}
	res := &WorkUpsert{MatchedBy: by}
	if row != nil {
		// The work as matching loaded it, before this write.
		res.PreviousMalID = row.MalID
	}
	if data.MalID != nil && *data.MalID != 0 && by != MatchedByMalID {
		holder, err := s.Works.FindByMalID(ctx, *data.MalID)
		if err != nil {
			return nil, err
		}
		if holder != nil && holder.ID != id {
			data.MalID = nil
			res.MalIDHeldBy = holder.ID
		}
	}
	data.ID = id
	if res.Work, err = s.Works.Upsert(ctx, &data, skipOnUpdate...); err != nil {
		return nil, err
	}
	return res, nil
}

// RecordLink points the manga link at workID, keyed on the URL alone (no
// name fallback that could rewrite another title's link). It returns the
// other existing work the link named before, if any. Without Links it does
// nothing.
func (s *WorkService) RecordLink(ctx context.Context, name, malURL, workID string) (string, error) {
	if s.Links == nil {
		return "", nil
	}
	_, previous, err := s.Links.UpsertByLink(ctx, linkrepo.UpsertInput{Name: name, Link: malURL, Type: linkrepo.RecordManga, RecordID: workID})
	if err != nil || previous == "" || previous == workID {
		return "", err
	}
	w, err := s.Works.FindByID(ctx, previous)
	if err != nil || w == nil {
		return "", err
	}
	return previous, nil
}

// matchMyAnimeList returns the matched work's id, how it matched, and the
// work as loaded while matching.
func (s *WorkService) matchMyAnimeList(ctx context.Context, malID *int, malURL string) (string, string, *workrepo.Work, error) {
	seen := map[string]*workrepo.Work{}
	live := func(id string) (bool, error) {
		if !linkrepo.IsRowID(id) {
			return false, nil
		}
		w, err := s.Works.FindByID(ctx, id)
		if w != nil {
			seen[id] = w
		}
		return w != nil, err
	}
	found := func(id, by string, err error) (string, string, *workrepo.Work, error) {
		if err != nil || id == "" {
			return "", "", nil, err
		}
		return id, by, seen[id], nil
	}
	hasMalID := malID != nil && *malID != 0
	if hasMalID && s.ExternalIDs != nil {
		e, err := s.ExternalIDs.Find(ctx, "work", "myanimelist", strconv.Itoa(*malID))
		if err != nil {
			return "", "", nil, err
		}
		if e != nil {
			if ok, err := live(e.MediaID); err != nil || ok {
				return found(e.MediaID, MatchedByExternalID, err)
			}
		}
	}
	if s.Links != nil {
		if malURL != "" {
			l, err := s.Links.FindByLink(ctx, malURL)
			if err != nil {
				return "", "", nil, err
			}
			if l != nil && l.Type == linkrepo.RecordManga {
				if ok, err := live(l.RowTarget()); err != nil || ok {
					return found(l.RowTarget(), MatchedByLink, err)
				}
			}
		}
		if hasMalID {
			id, err := linkrepo.FirstLive(ctx, s.Links, linkrepo.RecordManga, *malID, func(_ context.Context, id string) (bool, error) {
				return live(id)
			})
			if err != nil || id != "" {
				return found(id, MatchedByLink, err)
			}
		}
	}
	if hasMalID {
		w, err := s.Works.FindByMalID(ctx, *malID)
		if err != nil || w == nil {
			return "", "", nil, err
		}
		return w.ID, MatchedByMalID, w, nil
	}
	return "", "", nil, nil
}

func (s *WorkService) Upsert(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error) {
	return s.Works.Upsert(ctx, w)
}

func (s *WorkService) FindByMalID(ctx context.Context, malID int) (*workrepo.Work, error) {
	return s.Works.FindByMalID(ctx, malID)
}

func (s *WorkService) Delete(ctx context.Context, id string) error {
	return s.Works.Delete(ctx, id)
}

func (s *WorkService) FindByID(ctx context.Context, id string) (*workrepo.Work, error) {
	return s.Works.FindByID(ctx, id)
}

func (s *WorkService) LinkCharacter(ctx context.Context, workID, characterID, characterName, role string) error {
	if role == "" {
		role = "Unknown"
	}
	_, err := s.CharacterLinks.Upsert(ctx, &work_character_link.WorkCharacterLink{
		WorkID:        workID,
		CharacterID:   characterID,
		CharacterName: characterName,
		Role:          role,
	})
	return err
}

func (s *WorkService) Create(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error) {
	return s.Works.Insert(ctx, w)
}

func (s *WorkService) RestoreMalID(ctx context.Context, id string, malID int, prev *int) (workrepo.MalIDRestore, error) {
	return s.Works.RestoreMalID(ctx, id, malID, prev)
}

func (s *WorkService) UpdateFields(ctx context.Context, id string, cols map[string]any) error {
	return s.Works.UpdateColumns(ctx, id, cols)
}
