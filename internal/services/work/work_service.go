package work

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
// an existing work; a new one gets every column, except mal_id when
// skipOnUpdate lists it (the caller claims it with ClaimMalID once the
// catalog confirms the work is the MAL id's title). A new work is only
// ever inserted: Created means this call made it.
//
// work.mal_id is unique. When the work matched (by external_id or link) is
// not the one already holding the MAL id -- AniList created a work without
// a mal_id before the MAL scrape's older row was linked to it -- mal_id is
// left where it is and MalIDHeldBy names the holder: the scrape still
// updates the matched work, every run, rather than failing on the index.
func (s *WorkService) UpsertFromMyAnimeList(ctx context.Context, w *workrepo.Work, malURL string, skipOnUpdate []string) (*WorkUpsert, error) {
	data := *w
	data.ID = ""
	deferMalID := slices.Contains(skipOnUpdate, "mal_id")
	id, by, err := s.matchMyAnimeList(ctx, data.MalID, malURL)
	if err != nil {
		return nil, err
	}
	if id == "" {
		// Insert only: Created must mean this call made the work (the
		// caller may delete it). Lists are cleaned as Upsert cleans them.
		ins := data
		ins.Authors = cleanList(ins.Authors)
		ins.TitleSynonyms = cleanList(ins.TitleSynonyms)
		if deferMalID {
			ins.MalID = nil
		}
		saved, err := s.Works.Insert(ctx, &ins)
		if err == nil {
			return &WorkUpsert{Work: saved, Created: true, MatchedBy: MatchedByNone}, nil
		}
		if !errors.Is(err, workrepo.ErrMalIDTaken) {
			return nil, err
		}
		// Another worker inserted a work with this mal_id since the
		// match: that work is the match, updated like any other.
		holder, ferr := s.Works.FindByMalID(ctx, *data.MalID)
		if ferr != nil || holder == nil {
			return nil, errors.Join(err, ferr)
		}
		id, by = holder.ID, MatchedByMalID
	}
	res := &WorkUpsert{MatchedBy: by}
	if !deferMalID && data.MalID != nil && *data.MalID != 0 && by != MatchedByMalID {
		holder, err := s.Works.FindByMalID(ctx, *data.MalID)
		if err != nil {
			return nil, err
		}
		if holder != nil && holder.ID != id {
			data.MalID = nil
			res.MalIDHeldBy = holder.ID
		}
	}
	// Update only: a matched work deleted since the match is not
	// re-inserted (rowsql.ErrRowGone); the item's retry matches again.
	data.ID = id
	res.Work, err = s.Works.Update(ctx, &data, skipOnUpdate...)
	if errors.Is(err, workrepo.ErrMalIDTaken) && data.MalID != nil {
		// Another work took the mal_id since the look-up above: the
		// matched work is updated without it, as when it was held.
		holder, ferr := s.Works.FindByMalID(ctx, *data.MalID)
		if ferr != nil || holder == nil {
			return nil, errors.Join(err, ferr)
		}
		data.MalID, res.MalIDHeldBy = nil, holder.ID
		res.Work, err = s.Works.Update(ctx, &data, skipOnUpdate...)
	}
	if err != nil {
		return nil, fmt.Errorf("work %s matched for %s: %w", id, malURL, err)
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

func (s *WorkService) matchMyAnimeList(ctx context.Context, malID *int, malURL string) (string, string, error) {
	live := func(id string) (bool, error) {
		if !linkrepo.IsRowID(id) {
			return false, nil
		}
		w, err := s.Works.FindByID(ctx, id)
		return w != nil, err
	}
	hasMalID := malID != nil && *malID != 0
	if hasMalID && s.ExternalIDs != nil {
		e, err := s.ExternalIDs.Find(ctx, "work", "myanimelist", strconv.Itoa(*malID))
		if err != nil {
			return "", "", err
		}
		if e != nil {
			if ok, err := live(e.MediaID); err != nil || ok {
				return e.MediaID, MatchedByExternalID, err
			}
		}
	}
	if s.Links != nil {
		if malURL != "" {
			l, err := s.Links.FindByLink(ctx, malURL)
			if err != nil {
				return "", "", err
			}
			if l != nil && l.Type == linkrepo.RecordManga {
				if ok, err := live(l.RowTarget()); err != nil || ok {
					return l.RowTarget(), MatchedByLink, err
				}
			}
		}
		if hasMalID {
			id, err := linkrepo.FirstLive(ctx, s.Links, linkrepo.RecordManga, *malID, func(_ context.Context, id string) (bool, error) {
				return live(id)
			})
			if err != nil || id != "" {
				return id, MatchedByLink, err
			}
		}
	}
	if hasMalID {
		found, err := s.Works.FindByMalID(ctx, *malID)
		if err != nil || found == nil {
			return "", "", err
		}
		return found.ID, MatchedByMalID, nil
	}
	return "", "", nil
}

func cleanList(l types.JSONList) types.JSONList {
	if l == nil {
		return nil
	}
	return types.JSONList(types.CleanScrapedList(l))
}

func (s *WorkService) Delete(ctx context.Context, id string) error {
	return s.Works.Delete(ctx, id)
}

func (s *WorkService) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
	return s.Works.ClaimMalID(ctx, id, malID)
}

func (s *WorkService) Upsert(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error) {
	return s.Works.Upsert(ctx, w)
}

func (s *WorkService) FindByMalID(ctx context.Context, malID int) (*workrepo.Work, error) {
	return s.Works.FindByMalID(ctx, malID)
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

func (s *WorkService) UpdateFields(ctx context.Context, id string, cols map[string]any) error {
	return s.Works.UpdateColumns(ctx, id, cols)
}
