package anime

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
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
	if err := rowsql.Insert(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *AnimeRepository) UpdateColumns(ctx context.Context, id string, cols map[string]any) error {
	if len(cols) == 0 {
		return nil
	}
	_, err := rowsql.Update(ctx, r.db.DB, table, cols, true, nil, "id = ?", id)
	return err
}

// Upsert ports AnimeRepository.upsert. Every falsy field is dropped first
// (`!body[key]`). The row to update is the one with in.ID when it is given --
// and when no row has that id, a new row is inserted with it. Otherwise it is
// matched on title_en + title_jp when both are set, else on whichever one is.
// With neither title Node queried `title_jp = NULL`, which matches nothing, so
// the anime is inserted.
func (r *AnimeRepository) Upsert(ctx context.Context, in *Anime) (*Anime, error) {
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
