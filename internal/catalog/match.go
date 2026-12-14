package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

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
	// Conflicts are crossrefs already matched to a different title, or a
	// third-source id when the title already has another one for that
	// source: left alone and reported.
	Conflicts []string
	// Replaced are the title's rows for a third source that this record's
	// own earlier answer named, now replaced by the id it names instead
	// (MangaDex's MangaUpdates link was edited).
	Replaced []external_id.ExternalID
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
	return m.match(ctx, rec, dryRun, true, nil)
}

// MatchExisting is Match for a match-only source: a record that matches none
// of our titles comes back as Unmatched and nothing is written.
func (m *Matcher) MatchExisting(ctx context.Context, rec *Record, dryRun bool) (*Match, error) {
	return m.match(ctx, rec, dryRun, false, nil)
}

// MatchExistingIn is MatchExisting that calls ours once the record is known
// to be one of our titles, before anything is written or logged, and does
// the writes and logs in the context it returns (the title's progress
// item, so a conflict's Warn marks that item partial).
func (m *Matcher) MatchExistingIn(ctx context.Context, rec *Record, dryRun bool, ours func() context.Context) (*Match, error) {
	return m.match(ctx, rec, dryRun, false, ours)
}

func (m *Matcher) match(ctx context.Context, rec *Record, dryRun, create bool, ours func() context.Context) (*Match, error) {
	kind := rec.Ref.Kind
	out := &Match{}

	own, err := m.Data.FindExternalID(ctx, string(kind), rec.Ref.Source, rec.Ref.SourceID)
	if err != nil {
		return nil, err
	}
	if own != nil && !own.Retired() {
		out.MediaID, out.By = own.MediaID, MatchedByExternalID
		ref := rec.Ref
		out.Via = &ref
	}

	// Every crossref of the same kind is looked up, also when the own ref
	// matched, so the ones not yet linked get their external_id rows.
	var hits []crossHit
	// retiredMal is the MAL crossrefs skipped as retired: MAL answered that
	// the id is gone, so it is never matched or linked again.
	retiredMal := map[string]bool{}
	for _, cr := range rec.CrossRefs {
		if cr.Kind != kind {
			continue
		}
		e, err := m.Data.FindExternalID(ctx, string(kind), cr.Source, cr.SourceID)
		if err != nil {
			return nil, err
		}
		if e.Retired() {
			// Retired as gone at its source: never linked again, and not
			// a conflict either.
			if cr.Source == taxonomy.SourceMyAnimeList {
				retiredMal[cr.SourceID] = true
			}
			continue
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
	if ours != nil && out.MediaID != "" {
		ctx = ours()
	}
	if out.MediaID == "" {
		out.By = MatchedByCreated
		if !dryRun {
			held, err := m.create(ctx, kind, rec, retiredMal, out)
			if err != nil {
				return nil, err
			}
			if held != nil {
				// Another writer created the MAL id's title since the
				// lookup above: that title is the crossref's match.
				hits = append(hits, *held)
			}
		}
	}

	out.Links = append(out.Links, external_id.ExternalID{
		MediaKind: string(kind), Source: rec.Ref.Source, SourceID: rec.Ref.SourceID,
		MediaID: out.MediaID, URL: nonEmpty(rec.URL), MatchedBy: external_id.MatchedSource,
	})
	// A record whose crossrefs point at another title (the MAL link edited
	// to a different work) is not trusted for the crosswalk: its third-
	// source ids are neither linked nor allowed to replace ours.
	disagrees := false
	for _, h := range hits {
		if h.mediaID != "" && h.mediaID != out.MediaID {
			disagrees = true
		}
	}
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
			// link): the crosswalk. A title has one id per third source.
			if disagrees {
				out.Conflicts = append(out.Conflicts, fmt.Sprintf("%s also names %s; not linked to %s %s while its other crossrefs name another title",
					refString(rec.Ref), refString(h.ref), kind, out.MediaID))
				break
			}
			others, err := m.otherIDs(ctx, kind, out.MediaID, h.ref)
			if err != nil {
				return nil, err
			}
			if len(others) == 0 {
				link = true
				break
			}
			mine, err := m.namedBefore(ctx, rec.Ref, others)
			if err != nil {
				return nil, err
			}
			if mine {
				// Another stored record of the title still naming the old
				// id keeps it: then this is a disagreement, not an edit.
				elsewhere, err := m.namedElsewhere(ctx, kind, out.MediaID, rec.Ref, others)
				if err != nil {
					return nil, err
				}
				mine = !elsewhere
			}
			if mine {
				// This record named the old id last time: its link was
				// edited, so the new one replaces it.
				out.Replaced = append(out.Replaced, others...)
				link = true
				break
			}
			var ids []string
			for _, o := range others {
				ids = append(ids, o.SourceID)
			}
			out.Conflicts = append(out.Conflicts, fmt.Sprintf("%s names %s, but %s %s already has %s %s",
				refString(rec.Ref), refString(h.ref), kind, out.MediaID, h.ref.Source, strings.Join(ids, ", ")))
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
	for _, r := range out.Replaced {
		if _, err := m.Data.RetireExternalID(ctx, r.MediaKind, r.Source, r.SourceID); err != nil {
			return nil, err
		}
		m.Log.Info(ctx, "Replaced %s %s on %s %s: %s now names another", r.Source, r.SourceID, kind, out.MediaID, refString(rec.Ref))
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

// crossHit is a crossref the record carries and the title it names, if
// any.
type crossHit struct {
	ref     Ref
	mediaID string
	linked  bool // already in external_id
}

// create makes the record's new row, seeded with its MAL id. When another
// row holds that mal_id (unique on anime and work):
//
//   - the MAL crossref was retired (MAL says the id is gone): the row is
//     created without the mal_id, with a Warn, as the retired id is never
//     matched;
//   - otherwise another writer created the title since the match looked
//     the MAL id up: that row is the match (by crossref), as the MAL scrape
//     falls back to the holder, and its hit is returned for linking.
func (m *Matcher) create(ctx context.Context, kind taxonomy.MediaKind, rec *Record, retiredMal map[string]bool, out *Match) (*crossHit, error) {
	seed := seedFor(rec)
	id, err := m.Media.Create(ctx, kind, seed)
	if err == nil {
		out.MediaID = id
		return nil, nil
	}
	if !errors.Is(err, ErrMalIDTaken) || seed.MalID == nil {
		return nil, fmt.Errorf("creating %s for %s: %w", kind, refString(rec.Ref), err)
	}
	malID := *seed.MalID
	ref := Ref{Kind: kind, Source: taxonomy.SourceMyAnimeList, SourceID: strconv.Itoa(malID)}
	holder, ferr := m.Media.FindByMalID(ctx, kind, malID)
	if ferr != nil || holder == "" {
		return nil, errors.Join(fmt.Errorf("creating %s for %s: %w", kind, refString(rec.Ref), err), ferr)
	}
	if retiredMal[ref.SourceID] {
		seed.MalID = nil
		if id, err = m.Media.Create(ctx, kind, seed); err != nil {
			return nil, fmt.Errorf("creating %s for %s: %w", kind, refString(rec.Ref), err)
		}
		out.MediaID = id
		m.Log.Warn(ctx, "%s names %s, retired and still the mal_id of %s %s: created %s %s without it",
			refString(rec.Ref), refString(ref), kind, holder, kind, id)
		return nil, nil
	}
	out.MediaID, out.By, out.Via = holder, MatchedByCrossRef, &ref
	return &crossHit{ref: ref, mediaID: holder}, nil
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

// otherIDs is the title's external_id rows for ref's source under another id.
func (m *Matcher) otherIDs(ctx context.Context, kind taxonomy.MediaKind, mediaID string, ref Ref) ([]external_id.ExternalID, error) {
	rows, err := m.Data.ExternalIDs(ctx, string(kind), mediaID)
	if err != nil {
		return nil, err
	}
	var out []external_id.ExternalID
	for _, r := range rows {
		if r.Source == ref.Source && r.SourceID != ref.SourceID && !r.Retired() {
			out = append(out, r)
		}
	}
	return out, nil
}

// namedElsewhere says a stored record of the title, other than own's, names
// one of rows as a crossref.
func (m *Matcher) namedElsewhere(ctx context.Context, kind taxonomy.MediaKind, mediaID string, own Ref, rows []external_id.ExternalID) (bool, error) {
	stored, err := m.Data.SourceRecordsForMedia(ctx, string(kind), mediaID)
	if err != nil {
		return false, err
	}
	for _, sr := range stored {
		if sr.Source == own.Source && sr.SourceID == own.SourceID {
			continue
		}
		var other Record
		if json.Unmarshal([]byte(sr.Record), &other) != nil {
			continue
		}
		for _, cr := range other.CrossRefs {
			for _, r := range rows {
				if cr.Source == r.Source && cr.SourceID == r.SourceID {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// namedBefore says the stored (previous) answer of the record's own source
// id named every one of rows as a crossref: the same MangaDex manga
// produced them. A missing or unreadable record names nothing.
func (m *Matcher) namedBefore(ctx context.Context, own Ref, rows []external_id.ExternalID) (bool, error) {
	sr, err := m.Data.SourceRecord(ctx, string(own.Kind), own.Source, own.SourceID)
	if err != nil || sr == nil {
		return false, err
	}
	var prev Record
	if err := json.Unmarshal([]byte(sr.Record), &prev); err != nil {
		return false, nil
	}
	named := map[string]bool{}
	for _, cr := range prev.CrossRefs {
		named[cr.Source+"/"+cr.SourceID] = true
	}
	for _, r := range rows {
		if !named[r.Source+"/"+r.SourceID] {
			return false, nil
		}
	}
	return true, nil
}
