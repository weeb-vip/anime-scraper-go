package anime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"gorm.io/gorm"
)

const table = "anime"

type AnimeRepository struct {
	db *db.DB
}

func NewAnimeRepository(database *db.DB) Repository {
	return &AnimeRepository{db: database}
}

func (r *AnimeRepository) FindByID(ctx context.Context, id string) (*Anime, error) {
	var a Anime
	err := r.db.DB.WithContext(ctx).Where("id = ?", id).Take(&a).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *AnimeRepository) FindByMalID(ctx context.Context, malID int) (*Anime, error) {
	var a Anime
	err := r.db.DB.WithContext(ctx).Where("mal_id = ?", malID).Order("created_at, id").Take(&a).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *AnimeRepository) Insert(ctx context.Context, in *Anime) (*Anime, error) {
	clean := types.Columns(in, types.Truthy, "created_at", "updated_at")
	clean["id"] = uuid.NewString()
	var out Anime
	if err := rowsql.InsertNewSlug(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, malIDTaken(err)
	}
	return &out, nil
}

func (r *AnimeRepository) InsertAt(ctx context.Context, in *Anime) (*Anime, error) {
	if in.ID == "" {
		return nil, errors.New("anime: InsertAt needs an id")
	}
	clean := types.Columns(in, types.Truthy, "created_at", "updated_at")
	clean["id"] = in.ID
	var out Anime
	if err := rowsql.InsertNewSlug(ctx, r.db.DB, table, clean, &out); err != nil {
		// Only the primary key means the row exists: a slug collision
		// (after its retry) or anything else is the item's error.
		if c, ok := rowsql.UniqueConstraint(err); ok && rowsql.IsPrimaryKey(c) {
			return nil, fmt.Errorf("%w: %w", ErrIDTaken, err)
		}
		return nil, malIDTaken(err)
	}
	return &out, nil
}

// ErrIDTaken is InsertAt's error when a row with that id exists.
var ErrIDTaken = errors.New("anime: id already exists")

// ErrMalIDTaken is Insert's and InsertAt's error when another anime holds
// the mal_id (the unique "IDX_anime_mal_id_unique").
var ErrMalIDTaken = errors.New("anime: mal_id already held by another anime")

// malIDTaken wraps ErrMalIDTaken around a violation of the mal_id index;
// a slug collision (after its retry) or anything else is returned as is.
func malIDTaken(err error) error {
	if c, ok := rowsql.UniqueConstraint(err); ok && isMalIDIndex(c) {
		return fmt.Errorf("%w: %w", ErrMalIDTaken, err)
	}
	return err
}

// isMalIDIndex says a unique constraint is anime.mal_id's.
func isMalIDIndex(constraint string) bool {
	return strings.Contains(constraint, "mal_id")
}

// ClaimMalID gives the anime mal_id unless another anime holds it, and
// returns that holder's id when one does (work.ClaimMalID's twin).
func (r *AnimeRepository) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
	holder, err := r.FindByMalID(ctx, malID)
	if err != nil || holder != nil {
		if holder == nil || holder.ID == id {
			return "", err
		}
		return holder.ID, nil
	}
	// Recoverable: losing the race to another writer is answered below,
	// which inside a transaction needs the failed update in a savepoint.
	err = rowsql.Recoverable(ctx, r.db.DB, func(tx *gorm.DB) error {
		_, err := rowsql.Update(ctx, tx, table, map[string]any{"mal_id": malID}, true, nil, "id = ?", id)
		return err
	})
	if c, ok := rowsql.UniqueConstraint(err); ok && isMalIDIndex(c) {
		if holder, ferr := r.FindByMalID(ctx, malID); ferr == nil && holder != nil {
			return holder.ID, nil
		}
	}
	return "", err
}

func (r *AnimeRepository) UpdateColumns(ctx context.Context, id string, cols map[string]any) error {
	if len(cols) == 0 {
		return nil
	}
	_, err := rowsql.Update(ctx, r.db.DB, table, cols, true, nil, "id = ?", id)
	return err
}

func (r *AnimeRepository) Update(ctx context.Context, in *Anime, skip ...string) (*Anime, error) {
	clean := types.Columns(in, types.Truthy, "id", "created_at", "updated_at")
	for _, col := range skip {
		delete(clean, col)
	}
	var out Anime
	// Recoverable: a mal_id another row took since the caller looked
	// (ErrMalIDTaken) is answered by the caller, which inside a transaction
	// needs the failed update in a savepoint.
	err := rowsql.Recoverable(ctx, r.db.DB, func(tx *gorm.DB) error {
		return rowsql.UpdateExisting(ctx, tx, table, clean, &out, in.ID)
	})
	if err != nil {
		return nil, malIDTaken(err)
	}
	return &out, nil
}

// Upsert ports AnimeRepository.upsert. Every falsy field is dropped first
// (`!body[key]`). The row to update is the one with in.ID when it is given --
// and when no row has that id, a new row is inserted with it. Otherwise it is
// matched on title_en + title_jp when both are set, else on whichever one is.
// With neither title Node queried `title_jp = NULL`, which matches nothing, so
// the anime is inserted. skipOnUpdate columns are left out when an existing
// row is updated (an insert writes them).
func (r *AnimeRepository) Upsert(ctx context.Context, in *Anime, skipOnUpdate ...string) (*Anime, error) {
	clean := types.Columns(in, types.Truthy, "created_at", "updated_at")
	tx := r.db.DB.WithContext(ctx)

	var (
		found Anime
		err   error
		hit   bool
	)
	if in.ID != "" {
		err = tx.Where("id = ?", in.ID).Take(&found).Error
		hit = err == nil
	} else {
		te, hasEn := clean["title_en"]
		tj, hasJp := clean["title_jp"]
		switch {
		case hasEn && hasJp:
			err = tx.Where("title_en = ? AND title_jp = ?", te, tj).Take(&found).Error
			hit = err == nil
		case hasEn:
			err = tx.Where("title_en = ?", te).Take(&found).Error
			hit = err == nil
		case hasJp:
			err = tx.Where("title_jp = ?", tj).Take(&found).Error
			hit = err == nil
		}
	}
	if missing, err := rowsql.NotFound(err); err != nil && !missing {
		return nil, err
	}

	var out Anime
	if hit {
		delete(clean, "id")
		for _, col := range skipOnUpdate {
			delete(clean, col)
		}
		if _, err := rowsql.Update(ctx, r.db.DB, table, clean, true, &out, "id = ?", found.ID); err != nil {
			return nil, err
		}
		return &out, nil
	}

	if _, ok := clean["id"]; !ok {
		clean["id"] = uuid.NewString()
	}
	if err := rowsql.Insert(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FindUnclaimedByTitle is Upsert's title match restricted to rows nothing
// identifies: no mal_id, no external_id row, and no anime link of
// myanimelist_link resolving to them. Those are rows the Node scraper wrote
// before it kept MAL ids; anything else that shares a title is a different
// title (a remake, a sequel with the same name, or another source's row).
func (r *AnimeRepository) FindUnclaimedByTitle(ctx context.Context, titleEn, titleJp *string) (*Anime, error) {
	en := titleEn != nil && *titleEn != ""
	jp := titleJp != nil && *titleJp != ""
	tx := r.db.DB.WithContext(ctx).Table(table + " a")
	switch {
	case en && jp:
		tx = tx.Where("a.title_en = ? AND a.title_jp = ?", *titleEn, *titleJp)
	case en:
		tx = tx.Where("a.title_en = ?", *titleEn)
	case jp:
		tx = tx.Where("a.title_jp = ?", *titleJp)
	default:
		return nil, nil
	}
	var found Anime
	err := tx.Select("a.*").
		Where("a.mal_id IS NULL").
		Where(`NOT EXISTS (SELECT 1 FROM external_id e WHERE e.media_kind = 'anime' AND e.media_id = a.id)`).
		// Either column naming the row claims it: a link's RowTarget falls
		// back to anime_id when record_id is not a uuid.
		Where(`NOT EXISTS (SELECT 1 FROM myanimelist_link l WHERE l.type = 'anime'
			AND (l.record_id = a.id::text OR l.anime_id = a.id::text))`).
		Order("a.created_at, a.id").
		Take(&found).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &found, nil
}

func (r *AnimeRepository) SetSourceWork(ctx context.Context, animeID, workID string) error {
	_, err := rowsql.Update(ctx, r.db.DB, table, map[string]any{"source_work_id": workID}, true, nil, "id = ?", animeID)
	return err
}

func (r *AnimeRepository) Source(ctx context.Context, animeID string) (string, error) {
	var source *string
	err := r.db.DB.WithContext(ctx).Table(table).Select("source").Where("id = ?", animeID).Limit(1).Scan(&source).Error
	if err != nil || source == nil {
		return "", err
	}
	return *source, nil
}

// Duplicates is getDuplicates' SQL verbatim.
func (r *AnimeRepository) Duplicates(ctx context.Context) ([]Anime, error) {
	var out []Anime
	err := r.db.DB.WithContext(ctx).Raw(`
      SELECT t.*
FROM anime t
JOIN (
    SELECT title_en
    FROM anime
    GROUP BY title_en
    HAVING COUNT(*) > 1
) duplicates
ON t.title_en = duplicates.title_en
    `).Scan(&out).Error
	return out, err
}

func (r *AnimeRepository) Delete(ctx context.Context, id string) error {
	return r.db.DB.WithContext(ctx).Exec(`DELETE FROM "anime" WHERE "id" = ?`, id).Error
}

// WithGenresAfter is keyset paging over anime whose genres column holds a
// list (not NULL, "", "[]" or "null"), by id. Only id, the titles and genres
// are read.
func (r *AnimeRepository) WithGenresAfter(ctx context.Context, afterID string, limit int) ([]Anime, error) {
	q := r.db.DB.WithContext(ctx).Table(table).
		Select("id", "title_en", "title_jp", "genres").
		Where("genres IS NOT NULL AND btrim(genres) NOT IN ('', '[]', 'null')")
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var out []Anime
	err := q.Order("id").Limit(limit).Find(&out).Error
	return out, err
}

func (r *AnimeRepository) Count(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.DB.WithContext(ctx).Table(table).Count(&n).Error
	return n, err
}

// LinkedCount and Orphaned are validateAnimeIntegrity/findOrphanedAnime's
// queries, against the real table: Node named `myanimelist_links`, which does
// not exist, and compared uuid to varchar without a cast, so both failed.
func (r *AnimeRepository) LinkedCount(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.DB.WithContext(ctx).Raw(`
      SELECT COUNT(DISTINCT a.id) as count
      FROM anime a
      INNER JOIN myanimelist_link ml ON a.id::text = ml.anime_id
    `).Scan(&n).Error
	return n, err
}

func (r *AnimeRepository) Orphaned(ctx context.Context) ([]Anime, error) {
	var out []Anime
	err := r.db.DB.WithContext(ctx).Raw(`
      SELECT a.*
      FROM anime a
      LEFT JOIN myanimelist_link ml ON a.id::text = ml.anime_id
      WHERE ml.anime_id IS NULL
    `).Scan(&out).Error
	return out, err
}
