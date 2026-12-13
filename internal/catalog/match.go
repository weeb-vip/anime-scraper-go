package catalog

import (
	"context"
	"fmt"
	"strconv"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// How a record was matched to our title.
const (
	MatchedByExternalID = "external_id"
	MatchedByCrossRef   = "crossref"
	MatchedByCreated    = "created"
	// MatchedByNone: a match-only source's record matched none of ours.
	MatchedByNone = "none"
)

// Match is the matcher's answer for one record.
type Match struct {
	// MediaID is our anime or work id; "" for a dry run that would create.
	MediaID string
	By      string
	// Via is the ref that matched (the record's own, or the crossref).
	Via *Ref
	// Links are the external_id rows the match writes.
	Links []external_id.ExternalID
	// Conflicts are crossrefs already matched to a different title: left
	// alone and reported.
	Conflicts []string
}

// Created says the record had no match and a new row is (or would be) made.
func (m *Match) Created() bool { return m.By == MatchedByCreated }

// Unmatched says a match-only source's record matched none of our titles.
func (m *Match) Unmatched() bool { return m.By == MatchedByNone }

// Matcher finds our title for a record, in order:
//
//  1. external_id already holds the record's own ref;
//  2. a crossref the record carries (AniList's idMal) is ours: through
//     external_id, or for MAL ids the recorded myanimelist_link or the
//     anime/work mal_id column;
//  3. otherwise a new anime or work row is created (MatchExisting: nothing,
//     for match-only sources).
//
// A crossref into a third source (not MAL) that is linked to nothing yet is
// linked to the matched title: that is how MangaDex's MangaUpdates links
// become the crosswalk the mangaupdates source syncs from. It is never done
// for a title the record created, and never repoints an existing row.
//
// It never matches by title: two titles with the same name are common
// (remakes, sequels sharing a name), and a wrong match merges two titles'
// fields into one row, which is far worse than a duplicate.
type Matcher struct {
	Data  Data
	Media MediaStore
	Log   logger.Logger
}

// Match resolves rec. With dryRun nothing is written: a title that would be
// created comes back with an empty MediaID.
func (m *Matcher) Match(ctx context.Context, rec *Record, dryRun bool) (*Match, error) {
	return m.match(ctx, rec, dryRun, true)
}

// MatchExisting is Match for a match-only source: a record that matches none
// of our titles comes back as Unmatched and nothing is written.
func (m *Matcher) MatchExisting(ctx context.Context, rec *Record, dryRun bool) (*Match, error) {
	return m.match(ctx, rec, dryRun, false)
}

func (m *Matcher) match(ctx context.Context, rec *Record, dryRun, create bool) (*Match, error) {
	kind := rec.Ref.Kind
	out := &Match{}

	own, err := m.Data.FindExternalID(ctx, string(kind), rec.Ref.Source, rec.Ref.SourceID)
	if err != nil {
		return nil, err
	}
	if own != nil {
		out.MediaID, out.By = own.MediaID, MatchedByExternalID
		ref := rec.Ref
		out.Via = &ref
	}

	// Every crossref of the same kind is looked up, also when the own ref
	// matched, so the ones not yet linked get their external_id rows.
	type crossHit struct {
		ref     Ref
		mediaID string
		linked  bool // already in external_id
	}
	var hits []crossHit
	for _, cr := range rec.CrossRefs {
		if cr.Kind != kind {
			continue
		}
		e, err := m.Data.FindExternalID(ctx, string(kind), cr.Source, cr.SourceID)
		if err != nil {
			return nil, err
		}
		if e != nil {
			hits = append(hits, crossHit{ref: cr, mediaID: e.MediaID, linked: true})
			continue
		}
		if cr.Source != taxonomy.SourceMyAnimeList {
			hits = append(hits, crossHit{ref: cr})
			continue
		}
		malID, err := strconv.Atoi(cr.SourceID)
		if err != nil {
			continue
		}
		id, err := m.Media.FindByMalID(ctx, kind, malID)
		if err != nil {
			return nil, err
		}
		hits = append(hits, crossHit{ref: cr, mediaID: id})
	}

	if out.MediaID == "" {
		for _, h := range hits {
			if h.mediaID != "" {
				ref := h.ref
				out.MediaID, out.By, out.Via = h.mediaID, MatchedByCrossRef, &ref
				break
			}
		}
	}

	if out.MediaID == "" && !create {
		out.By = MatchedByNone
		return out, nil
	}
	if out.MediaID == "" {
		out.By = MatchedByCreated
		if !dryRun {
			id, err := m.Media.Create(ctx, kind, seedFor(rec))
			if err != nil {
				return nil, fmt.Errorf("creating %s for %s: %w", kind, refString(rec.Ref), err)
			}
			out.MediaID = id
		}
	}

	out.Links = append(out.Links, external_id.ExternalID{
		MediaKind: string(kind), Source: rec.Ref.Source, SourceID: rec.Ref.SourceID,
		MediaID: out.MediaID, URL: nonEmpty(rec.URL), MatchedBy: external_id.MatchedSource,
	})
	for _, h := range hits {
		var link bool
		switch {
		case h.mediaID != "" && h.mediaID != out.MediaID:
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("%s is %s %s, but %s is %s",
				refString(h.ref), kind, h.mediaID, refString(rec.Ref), describeID(out.MediaID)))
		case h.linked:
			// already there
		case h.mediaID != "":
			// resolved to this title through the link or mal_id
			link = true
		case out.Created() && h.ref.Source == taxonomy.SourceMyAnimeList:
			// the new row carries this MAL id
			link = true
		case !out.Created() && h.ref.Source != taxonomy.SourceMyAnimeList:
			// an id in a third source, not linked to anything yet, named by
			// a record that matched one of ours (MangaDex's MangaUpdates
			// link): the crosswalk
			link = true
		}
		if link {
			out.Links = append(out.Links, external_id.ExternalID{
				MediaKind: string(kind), Source: h.ref.Source, SourceID: h.ref.SourceID,
				MediaID: out.MediaID, MatchedBy: external_id.MatchedCrossRef,
			})
		}
	}

	if dryRun {
		return out, nil
	}
	for i := range out.Links {
		if _, err := m.Data.LinkExternalID(ctx, &out.Links[i]); err != nil {
			return nil, err
		}
	}
	for _, c := range out.Conflicts {
		m.Log.Warn(ctx, "Crossref conflict, left as it is: %s", c)
	}
	return out, nil
}

// seedFor is a new row: titles, the type, and the MAL id when the record
// names one (so the MAL scraper's mal_id lookups find it).
func seedFor(rec *Record) Seed {
	var s Seed
	for _, t := range rec.Titles {
		text := t.Text
		if text == "" {
			continue
		}
		switch t.Lang {
		case "romaji":
			if s.TitleRomaji == nil {
				s.TitleRomaji = &text
			}
		case "en":
			if s.TitleEn == nil {
				s.TitleEn = &text
			}
		case "ja":
			if s.TitleJp == nil {
				s.TitleJp = &text
			}
		}
	}
	for _, cr := range rec.CrossRefs {
		if cr.Kind == rec.Ref.Kind && cr.Source == taxonomy.SourceMyAnimeList {
			if n, err := strconv.Atoi(cr.SourceID); err == nil {
				s.MalID = &n
				break
			}
		}
	}
	if rec.Format != nil {
		table := animeTypes
		if rec.Ref.Kind == taxonomy.MediaWork {
			table = workTypes
		}
		if t, ok := table[*rec.Format]; ok {
			s.Type = &t
		}
	}
	return s
}

func refString(r Ref) string { return fmt.Sprintf("%s:%s:%s", r.Source, r.Kind, r.SourceID) }

func describeID(id string) string {
	if id == "" {
		return "a new title"
	}
	return id
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
