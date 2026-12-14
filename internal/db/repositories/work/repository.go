package work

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

const table = "work"

type WorkRepository struct {
	db *db.DB
}

func NewWorkRepository(database *db.DB) Repository {
	return &WorkRepository{db: database}
}

func (r *WorkRepository) findOne(ctx context.Context, where string, arg any) (*Work, error) {
	var w Work
	err := r.db.DB.WithContext(ctx).Where(where, arg).Take(&w).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *WorkRepository) Delete(ctx context.Context, id string) error {
	return r.db.DB.WithContext(ctx).Exec(`DELETE FROM "work" WHERE "id" = ?`, id).Error
}

func (r *WorkRepository) FindByID(ctx context.Context, id string) (*Work, error) {
	return r.findOne(ctx, "id = ?", id)
}

func (r *WorkRepository) FindByMalID(ctx context.Context, malID int) (*Work, error) {
	return r.findOne(ctx, "mal_id = ?", malID)
}

func (r *WorkRepository) FindAllByType(ctx context.Context, t Type) ([]Work, error) {
	var out []Work
	err := r.db.DB.WithContext(ctx).Where("type = ?", string(t)).Find(&out).Error
	return out, err
}

// Upsert ports WorkRepository.upsert: only nil fields are dropped (0 and ""
// behind a pointer are written), authors and synonyms are cleaned, and the
// match is on mal_id -- looked up only when it is truthy, as in Node.
//
// On insert the list columns are always written: the entity's transformer
// turned an absent list into "[]".
//
// With in.ID set, that row is the one updated when it exists (the caller has
// matched it already); skipOnUpdate columns are not written to an existing
// row.
func (r *WorkRepository) Upsert(ctx context.Context, in *Work, skipOnUpdate ...string) (*Work, error) {
	clean := types.Columns(in, types.Defined, "created_at", "updated_at")
	if in.Authors != nil {
		clean["authors"] = types.JSONList(types.CleanScrapedList(in.Authors))
	}
	if in.TitleSynonyms != nil {
		clean["title_synonyms"] = types.JSONList(types.CleanScrapedList(in.TitleSynonyms))
	}

	var existing *Work
	if in.ID != "" {
		var err error
		if existing, err = r.FindByID(ctx, in.ID); err != nil {
			return nil, err
		}
	}
	if existing == nil && in.MalID != nil && *in.MalID != 0 {
		var err error
		if existing, err = r.FindByMalID(ctx, *in.MalID); err != nil {
			return nil, err
		}
	}

	var out Work
	if existing != nil {
		delete(clean, "id")
		for _, col := range skipOnUpdate {
			delete(clean, col)
		}
		if _, err := rowsql.Update(ctx, r.db.DB, table, clean, true, &out, "id = ?", existing.ID); err != nil {
			return nil, err
		}
		return &out, nil
	}

	if _, ok := clean["id"]; !ok {
		clean["id"] = uuid.NewString()
	}
	for _, col := range []string{"authors", "title_synonyms"} {
		if _, ok := clean[col]; !ok {
			clean[col] = types.JSONList{}
		}
	}
	if err := rowsql.Insert(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *WorkRepository) Update(ctx context.Context, in *Work, skip ...string) (*Work, error) {
	clean := types.Columns(in, types.Defined, "id", "created_at", "updated_at")
	if in.Authors != nil {
		clean["authors"] = types.JSONList(types.CleanScrapedList(in.Authors))
	}
	if in.TitleSynonyms != nil {
		clean["title_synonyms"] = types.JSONList(types.CleanScrapedList(in.TitleSynonyms))
	}
	for _, col := range skip {
		delete(clean, col)
	}
	var out Work
	// Recoverable: a mal_id another work took since the caller looked
	// (ErrMalIDTaken) is answered by the caller, which inside a transaction
	// needs the failed update in a savepoint.
	err := rowsql.Recoverable(ctx, r.db.DB, func(tx *gorm.DB) error {
		return rowsql.UpdateExisting(ctx, tx, table, clean, &out, in.ID)
	})
	if c, ok := rowsql.UniqueConstraint(err); ok && isMalIDIndex(c) {
		return nil, fmt.Errorf("%w: %w", ErrMalIDTaken, err)
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *WorkRepository) Insert(ctx context.Context, in *Work) (*Work, error) {
	clean := types.Columns(in, types.Defined, "created_at", "updated_at")
	clean["id"] = uuid.NewString()
	for _, col := range []string{"authors", "title_synonyms"} {
		if _, ok := clean[col]; !ok {
			clean[col] = types.JSONList{}
		}
	}
	var out Work
	if err := rowsql.InsertNewSlug(ctx, r.db.DB, table, clean, &out); err != nil {
		// Only the mal_id index means another work holds it: a slug
		// collision (after its retry) or anything else is the error.
		if c, ok := rowsql.UniqueConstraint(err); ok && isMalIDIndex(c) {
			return nil, fmt.Errorf("%w: %w", ErrMalIDTaken, err)
		}
		return nil, err
	}
	return &out, nil
}

func (r *WorkRepository) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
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

// isMalIDIndex says a unique constraint is work.mal_id's
// ("IDX_work_mal_id").
func isMalIDIndex(constraint string) bool {
	return strings.Contains(constraint, "mal_id")
}

// ErrMalIDTaken is Insert's error when another work holds the mal_id.
var ErrMalIDTaken = errors.New("work: mal_id already held by another work")

func (r *WorkRepository) UpdateColumns(ctx context.Context, id string, cols map[string]any) error {
	if len(cols) == 0 {
		return nil
	}
	_, err := rowsql.Update(ctx, r.db.DB, table, cols, true, nil, "id = ?", id)
	return err
}
