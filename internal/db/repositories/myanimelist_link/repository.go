package myanimelist_link

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

const table = "myanimelist_link"

type MyanimelistLinkRepository struct {
	db *db.DB
}

func NewMyanimelistLinkRepository(database *db.DB) Repository {
	return &MyanimelistLinkRepository{db: database}
}

func (r *MyanimelistLinkRepository) Repoint(ctx context.Context, from, to string) (int64, error) {
	var n int64
	// Each column on its own: a link whose record_id names a live row and
	// whose stale anime_id names from keeps its record_id.
	for _, col := range []string{"record_id", "anime_id"} {
		res := r.db.DB.WithContext(ctx).Exec(`UPDATE myanimelist_link SET `+col+` = ?, updated_at = CURRENT_TIMESTAMP WHERE `+col+` = ?`, to, from)
		if res.Error != nil {
			return n, res.Error
		}
		n += res.RowsAffected
	}
	return n, nil
}

func (r *MyanimelistLinkRepository) FindByLink(ctx context.Context, link string) (*MyanimelistLink, error) {
	var l MyanimelistLink
	err := r.db.DB.WithContext(ctx).Where("link = ?", link).Take(&l).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &l, nil
}

// ResolveByLink is Node's `found.recordId ?? found.animeId`, then null when
// that is empty: record_id wins whenever it is not NULL, even if it is ”.
func (r *MyanimelistLinkRepository) ResolveByLink(ctx context.Context, link string) (*Resolved, error) {
	found, err := r.FindByLink(ctx, link)
	if err != nil || found == nil {
		return nil, err
	}
	var id string
	if found.RecordID != nil {
		id = *found.RecordID
	} else if found.AnimeID != nil {
		id = *found.AnimeID
	}
	if id == "" {
		return nil, nil
	}
	return &Resolved{Type: found.Type, RecordID: id}, nil
}

func (r *MyanimelistLinkRepository) FindAllByType(ctx context.Context, t RecordType) ([]MyanimelistLink, error) {
	var out []MyanimelistLink
	err := r.db.DB.WithContext(ctx).Where("type = ?", string(t)).Find(&out).Error
	return out, err
}

// malIDLinks is every link of type t for the MAL id, with or without the
// title slug (or person's name), oldest first. Only anime, manga and staff
// links are keyed on a MAL id.
func (r *MyanimelistLinkRepository) malIDLinks(ctx context.Context, t RecordType, malID int) ([]MyanimelistLink, error) {
	seg, ok := urlSegment[t]
	if !ok {
		return nil, nil
	}
	base := fmt.Sprintf("https://myanimelist.net/%s/%d", seg, malID)
	var rows []MyanimelistLink
	err := r.db.DB.WithContext(ctx).
		Where("type = ? AND (link = ? OR link LIKE ?)", string(t), base, base+"/%").
		Order("id").Find(&rows).Error
	return rows, err
}

func (r *MyanimelistLinkRepository) TargetsByMalID(ctx context.Context, t RecordType, malID int) ([]Resolved, error) {
	rows, err := r.malIDLinks(ctx, t, malID)
	if err != nil {
		return nil, err
	}
	var out []Resolved
	seen := map[string]bool{}
	for i := range rows {
		// A legacy id that is not a uuid names no row and is skipped.
		if id := rows[i].RowTarget(); id != "" && !seen[id] {
			seen[id] = true
			out = append(out, Resolved{Type: rows[i].Type, RecordID: id})
		}
	}
	return out, nil
}

// FindNewAnime is getAllNewAnime: anime links whose created_at is between
// now-days and now (days at least 1). created_at is a timestamp without time
// zone; Node compared it with UTC ISO strings, so the bounds are UTC here.
func (r *MyanimelistLinkRepository) FindNewAnime(ctx context.Context, days int) ([]MyanimelistLink, error) {
	if days < 1 {
		days = 1
	}
	now := time.Now().UTC()
	since := now.AddDate(0, 0, -days)
	layout := "2006-01-02T15:04:05.000Z"
	var out []MyanimelistLink
	err := r.db.DB.WithContext(ctx).
		Where("type = ? AND created_at BETWEEN ? AND ?", string(RecordAnime), since.Format(layout), now.Format(layout)).
		Find(&out).Error
	return out, err
}

// AnimeLinksForYear is getAnimeLinksForYear's SQL verbatim.
func (r *MyanimelistLinkRepository) AnimeLinksForYear(ctx context.Context, year int) ([]string, error) {
	start := fmt.Sprintf("%d-01-01T00:00:00Z", year)
	nextYear := fmt.Sprintf("%d-01-01T00:00:00Z", year+1)

	var out []string
	err := r.db.DB.WithContext(ctx).Raw(`
      SELECT l.link
      FROM myanimelist_link l
      -- anime.id is uuid, the link's columns are varchar, so one side has to
      -- be cast. Casting the uuid to text rather than the text to uuid: a
      -- record_id that is not a well-formed uuid then simply fails to match,
      -- where ::uuid would abort the whole query on the first bad row.
      JOIN anime a ON a.id::text = COALESCE(l.record_id, l.anime_id)
      WHERE l.type = @type
        AND a.start_date IS NOT NULL
        AND a.start_date < @next_year
        AND (
          a.start_date >= @start
          OR a.end_date >= @start
          OR (a.end_date IS NULL AND a.status = 'Currently Airing')
        )
      ORDER BY a.start_date, l.id
      `, map[string]any{"type": string(RecordAnime), "start": start, "next_year": nextYear}).Scan(&out).Error
	if out == nil {
		out = []string{}
	}
	return out, err
}

// Upsert ports MyanimelistlinkRepository.upsert: falsy fields dropped,
// anime_id mirrored into record_id, matched on the link and then on
// name+type. A field missing from the body matched nothing in Node (`= NULL`),
// so a lookup on it is skipped here.
func (r *MyanimelistLinkRepository) Upsert(ctx context.Context, in UpsertInput) (*MyanimelistLink, error) {
	out, _, err := r.upsert(ctx, in, true)
	return out, err
}

func (r *MyanimelistLinkRepository) UpsertByLink(ctx context.Context, in UpsertInput) (*MyanimelistLink, string, error) {
	if in.Link == "" {
		return nil, "", fmt.Errorf("myanimelist_link: UpsertByLink needs a link")
	}
	return r.upsert(ctx, in, false)
}

// upsert also returns the RowTarget of the row it updated, before the
// update ("" when it inserted).
func (r *MyanimelistLinkRepository) upsert(ctx context.Context, in UpsertInput, byName bool) (*MyanimelistLink, string, error) {
	clean := map[string]any{}
	for col, v := range map[string]string{
		"type": string(in.Type), "name": in.Name, "link": in.Link,
		"anime_id": in.AnimeID, "record_id": in.RecordID,
	} {
		if v != "" {
			clean[col] = v
		}
	}
	if in.AnimeID != "" && in.RecordID == "" {
		clean["record_id"] = in.AnimeID
	}

	tx := r.db.DB.WithContext(ctx)
	var found MyanimelistLink
	hit := false
	if in.Link != "" {
		err := tx.Where("link = ?", in.Link).Take(&found).Error
		if missing, err := rowsql.NotFound(err); err != nil {
			return nil, "", err
		} else {
			hit = !missing
		}
	}
	// URL-keyed: the same MAL id under another slug form is the same
	// title (MAL renames slugs), so that row is moved to this URL. Names
	// are never matched here: remakes share them.
	if !hit && !byName {
		if t, id, ok := malIDOf(in.Link); ok && (in.Type == "" || in.Type == t) {
			rows, err := r.malIDLinks(ctx, t, id)
			if err != nil {
				return nil, "", err
			}
			if len(rows) > 0 {
				found, hit = rows[0], true
			}
		}
	}
	if !hit && byName && in.Name != "" && in.Type != "" {
		err := tx.Where("name = ? AND type = ?", in.Name, string(in.Type)).Take(&found).Error
		if missing, err := rowsql.NotFound(err); err != nil {
			return nil, "", err
		} else {
			hit = !missing
		}
	}

	var out MyanimelistLink
	if hit {
		if _, err := rowsql.Update(ctx, r.db.DB, table, clean, true, &out, "id = ?", found.ID); err != nil {
			return nil, "", err
		}
		return &out, found.RowTarget(), nil
	}
	if err := rowsql.Insert(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, "", err
	}
	return &out, "", nil
}

var reMalIDURL = regexp.MustCompile(`^https://myanimelist\.net/(anime|manga|people)/(\d+)(?:/|$)`)

// urlSegment is the MAL URL path segment of the record types keyed on a
// MAL id: anime and manga pages, and people (staff) pages.
var urlSegment = map[RecordType]string{
	RecordAnime: "anime",
	RecordManga: "manga",
	RecordStaff: "people",
}

// malIDOf is the record type and MAL id of an anime, manga or people page
// URL.
func malIDOf(link string) (RecordType, int, bool) {
	m := reMalIDURL.FindStringSubmatch(link)
	if m == nil {
		return "", 0, false
	}
	id, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, false
	}
	for t, seg := range urlSegment {
		if seg == m[1] {
			return t, id, true
		}
	}
	return "", 0, false
}
