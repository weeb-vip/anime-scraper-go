package anime_character

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"gorm.io/gorm"
)

const table = "anime_character"

type AnimeCharacterRepository struct {
	db *db.DB
}

func NewAnimeCharacterRepository(database *db.DB) Repository {
	return &AnimeCharacterRepository{db: database}
}

var meta = []string{"id", "created_at", "updated_at"}

func (r *AnimeCharacterRepository) FindByMalCharacterID(ctx context.Context, malCharacterID int) (*AnimeCharacter, error) {
	var c AnimeCharacter
	err := r.db.DB.WithContext(ctx).Where("mal_character_id = ?", malCharacterID).Take(&c).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *AnimeCharacterRepository) findByID(ctx context.Context, id string) (*AnimeCharacter, error) {
	var c AnimeCharacter
	err := r.db.DB.WithContext(ctx).Where("id = ?", id).Take(&c).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *AnimeCharacterRepository) merge(ctx context.Context, found *AnimeCharacter, data map[string]any) (*AnimeCharacter, error) {
	var out AnimeCharacter
	if err := rowsql.SaveMerge(ctx, r.db.DB, table, "id", found.ID, found, data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// recoverable runs a write whose unique violation the caller answers (by
// re-reading the winner) as rowsql.Recoverable: in a savepoint inside a
// transaction, so the transaction survives it.
func (r *AnimeCharacterRepository) recoverable(ctx context.Context, fn func(r *AnimeCharacterRepository) (*AnimeCharacter, error)) (*AnimeCharacter, error) {
	var out *AnimeCharacter
	err := rowsql.Recoverable(ctx, r.db.DB, func(tx *gorm.DB) error {
		var err error
		out, err = fn(&AnimeCharacterRepository{db: &db.DB{DB: tx}})
		return err
	})
	return out, err
}

func (r *AnimeCharacterRepository) insert(ctx context.Context, cols map[string]any) (*AnimeCharacter, error) {
	if id, _ := cols["id"].(string); id == "" {
		cols["id"] = uuid.NewString()
	}
	var out AnimeCharacter
	if err := rowsql.Insert(ctx, r.db.DB, table, cols, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Upsert is the legacy per-anime save({...found, ...data}) keyed on
// (anime_id, name). A nil anime_id matched nothing in Node (`= NULL`).
func (r *AnimeCharacterRepository) Upsert(ctx context.Context, in *AnimeCharacter) (*AnimeCharacter, error) {
	if in.AnimeID != nil {
		var found AnimeCharacter
		err := r.db.DB.WithContext(ctx).Where("anime_id = ? AND name = ?", *in.AnimeID, in.Name).Take(&found).Error
		missing, err := rowsql.NotFound(err)
		if err != nil {
			return nil, err
		}
		if !missing {
			return r.merge(ctx, &found, types.Columns(in, types.Defined, meta...))
		}
	}
	return r.insert(ctx, types.Columns(in, types.InsertValue, "created_at", "updated_at"))
}

// UpsertByMalCharacterID ports upsertByMalCharacterId: identity's given
// fields are written to the row with this MAL id; a new row is seeded from
// {...onInsert, ...identity}. Losing an insert race (23505) merges into the
// winner.
func (r *AnimeCharacterRepository) UpsertByMalCharacterID(ctx context.Context, malCharacterID int, identity, onInsert *AnimeCharacter) (*AnimeCharacter, error) {
	present := types.Columns(identity, types.Defined, meta...)
	present["mal_character_id"] = int64(malCharacterID)

	found, err := r.FindByMalCharacterID(ctx, malCharacterID)
	if err != nil {
		return nil, err
	}
	if found != nil {
		return r.merge(ctx, found, present)
	}

	cols := types.Columns(onInsert, types.InsertValue, meta...)
	for k, v := range present {
		cols[k] = v
	}
	// NOT NULL columns a Node caller always supplied one way or the other.
	for _, col := range []string{"name", "role"} {
		if _, ok := cols[col]; !ok {
			cols[col] = ""
		}
	}
	saved, err := r.recoverable(ctx, func(r *AnimeCharacterRepository) (*AnimeCharacter, error) { return r.insert(ctx, cols) })
	if err == nil {
		return saved, nil
	}
	if !rowsql.IsUniqueViolation(err) {
		return nil, err
	}
	insertErr := err
	winner, err := r.FindByMalCharacterID(ctx, malCharacterID)
	if err != nil {
		return nil, err
	}
	if winner == nil {
		return nil, insertErr
	}
	return r.merge(ctx, winner, present)
}

// ResolveCanonical ports resolveCanonical, every branch:
//   - no MAL id, or the legacy row already holds it: the legacy row;
//   - a row already holds the id: that row;
//   - the legacy row holds a different id (two characters merged by name):
//     a new row for this id, seeded from the legacy row's fields;
//   - otherwise the legacy row is promoted to the id, and losing that race
//     to a concurrent writer returns the winner.
func (r *AnimeCharacterRepository) ResolveCanonical(ctx context.Context, legacy *AnimeCharacter, malCharacterID *int) (*AnimeCharacter, error) {
	if malCharacterID == nil || *malCharacterID == 0 {
		return legacy, nil
	}
	mal := *malCharacterID
	if legacy.MalCharacterID != nil && *legacy.MalCharacterID == mal {
		return legacy, nil
	}

	existing, err := r.FindByMalCharacterID(ctx, mal)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	if legacy.MalCharacterID != nil && *legacy.MalCharacterID != 0 {
		fields := *legacy
		fields.ID = ""
		fields.MalCharacterID = nil
		return r.UpsertByMalCharacterID(ctx, mal, &AnimeCharacter{}, &fields)
	}

	promoted := *legacy
	promoted.MalCharacterID = &mal
	var saved *AnimeCharacter
	current, err := r.findByID(ctx, legacy.ID)
	if err != nil {
		return nil, err
	}
	if current != nil {
		saved, err = r.recoverable(ctx, func(r *AnimeCharacterRepository) (*AnimeCharacter, error) {
			return r.merge(ctx, current, types.Columns(&promoted, types.Defined, meta...))
		})
	} else {
		// save() of an entity whose row is gone inserts it.
		saved, err = r.recoverable(ctx, func(r *AnimeCharacterRepository) (*AnimeCharacter, error) {
			return r.insert(ctx, types.Columns(&promoted, types.InsertValue, "created_at", "updated_at"))
		})
	}
	if err == nil {
		return saved, nil
	}
	if !rowsql.IsUniqueViolation(err) {
		return nil, err
	}
	return r.FindByMalCharacterID(ctx, mal)
}

// UpdateProfile is updateCharacterProfile's update({malCharacterID}, fields).
func (r *AnimeCharacterRepository) UpdateProfile(ctx context.Context, malCharacterID int, p Profile) error {
	fields := map[string]any{}
	for col, v := range map[string]*string{"name": p.Name, "image": p.Image, "title": p.Title, "summary": p.Summary} {
		if v != nil {
			fields[col] = *v
		}
	}
	if len(fields) == 0 {
		return nil
	}
	_, err := rowsql.Update(ctx, r.db.DB, table, fields, true, nil, "mal_character_id = ?", malCharacterID)
	return err
}
