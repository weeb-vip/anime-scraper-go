// Package rowsql is the handful of statements every repository builds the
// same way: an insert or update of exactly the columns given, returning the
// row as the database now holds it (defaults and trigger output included).
package rowsql

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"gorm.io/gorm"
)

func quote(ident string) string { return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"` }

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Insert writes cols as a new row of table and scans it back into out.
// Columns not in cols take their database default, as TypeORM's DEFAULT did.
func Insert(ctx context.Context, db *gorm.DB, table string, cols map[string]any, out any) error {
	keys := sortedKeys(cols)
	var sql string
	args := make([]any, 0, len(keys))
	if len(keys) == 0 {
		sql = fmt.Sprintf("INSERT INTO %s DEFAULT VALUES RETURNING *", quote(table))
	} else {
		names := make([]string, len(keys))
		marks := make([]string, len(keys))
		for i, k := range keys {
			names[i] = quote(k)
			marks[i] = "?"
			args = append(args, cols[k])
		}
		sql = fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING *",
			quote(table), strings.Join(names, ", "), strings.Join(marks, ", "))
	}
	return db.WithContext(ctx).Raw(sql, args...).Scan(out).Error
}

// Update sets cols on the rows matching where, and updated_at to
// CURRENT_TIMESTAMP when touch is set (TypeORM's UpdateDateColumn), scanning
// the result into out. out may be nil. It returns the number of rows updated.
func Update(ctx context.Context, db *gorm.DB, table string, cols map[string]any, touch bool, out any, where string, whereArgs ...any) (int64, error) {
	keys := sortedKeys(cols)
	sets := make([]string, 0, len(keys)+1)
	args := make([]any, 0, len(keys)+len(whereArgs))
	for _, k := range keys {
		sets = append(sets, quote(k)+" = ?")
		args = append(args, cols[k])
	}
	if touch {
		sets = append(sets, `"updated_at" = CURRENT_TIMESTAMP`)
	}
	if len(sets) == 0 {
		return 0, errors.New("rowsql: update with no columns")
	}
	args = append(args, whereArgs...)
	sql := fmt.Sprintf("UPDATE %s SET %s WHERE %s", quote(table), strings.Join(sets, ", "), where)
	if out == nil {
		res := db.WithContext(ctx).Exec(sql, args...)
		return res.RowsAffected, res.Error
	}
	res := db.WithContext(ctx).Raw(sql+" RETURNING *", args...).Scan(out)
	return res.RowsAffected, res.Error
}

// SaveMerge is TypeORM's save({...found, ...data}) on a row that exists:
// only the columns whose value differs from found are written, and
// updated_at moves only when something did. out receives the row after.
// found and out are pointers to the same struct type; idCol is the key.
func SaveMerge(ctx context.Context, db *gorm.DB, table, idCol string, id any, found any, data map[string]any, out any) error {
	current := types.Columns(found, types.All)
	changed := map[string]any{}
	for k, v := range data {
		if k == idCol || k == "created_at" || k == "updated_at" {
			continue
		}
		if cur, ok := current[k]; ok && types.SameValue(cur, v) {
			continue
		}
		changed[k] = v
	}
	if len(changed) == 0 {
		return db.WithContext(ctx).Table(table).Where(quote(idCol)+" = ?", id).Take(out).Error
	}
	_, hasUpdatedAt := current["updated_at"]
	_, err := Update(ctx, db, table, changed, hasUpdatedAt, out, quote(idCol)+" = ?", id)
	return err
}

// IsUniqueViolation is postgres error 23505.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// UniqueConstraint is the constraint (or unique index) a unique violation
// names, and whether err is one.
func UniqueConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

// IsPrimaryKey says a constraint name is a primary key's: "PK_..." as the
// migrations (and TypeORM) name them, or postgres's default "..._pkey".
func IsPrimaryKey(constraint string) bool {
	return strings.HasPrefix(constraint, "PK_") || strings.HasSuffix(constraint, "_pkey")
}

// IsURLSlug says a constraint name is a url_slug unique index's
// ("IDX_anime_url_slug", "IDX_work_url_slug").
func IsURLSlug(constraint string) bool {
	return strings.Contains(constraint, "url_slug")
}

// InsertNewSlug is Insert for a table whose url_slug a trigger fills:
// two concurrent inserts can pick the same free slug, and the loser's
// unique violation goes away on a second try (the trigger then sees the
// winner's slug and picks another). One retry; any other error, or a
// second slug collision, is returned as is.
//
// Each attempt is Recoverable, so the retry (and a caller's own recovery
// from a mal_id or primary key violation) works inside a transaction too.
func InsertNewSlug(ctx context.Context, db *gorm.DB, table string, cols map[string]any, out any) error {
	insert := func(tx *gorm.DB) error { return Insert(ctx, tx, table, cols, out) }
	err := Recoverable(ctx, db, insert)
	if c, ok := UniqueConstraint(err); ok && IsURLSlug(c) {
		err = Recoverable(ctx, db, insert)
	}
	return err
}

// Recoverable runs fn, a statement whose error the caller may recover from
// (a unique violation it answers by re-reading or retrying). Inside a
// transaction a failed statement aborts the whole transaction (every later
// statement fails with 25P02), so there fn runs in a savepoint that is
// rolled back on error; outside one it runs as it is.
func Recoverable(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	if InTransaction(db) {
		return db.WithContext(ctx).Transaction(fn)
	}
	return fn(db)
}

// InTransaction says db is a transaction's (its statements run in it).
func InTransaction(db *gorm.DB) bool {
	c, ok := db.Statement.ConnPool.(gorm.TxCommitter)
	return ok && c != nil
}

// ErrRowGone is an update-only write's error when the row no longer exists
// (deleted since the caller matched it).
var ErrRowGone = errors.New("row no longer exists")

// UpdateExisting updates the row where id = ? and fails with ErrRowGone when
// there is none: it never inserts. out receives the row after.
func UpdateExisting(ctx context.Context, db *gorm.DB, table string, cols map[string]any, out any, id string) error {
	n, err := Update(ctx, db, table, cols, true, out, "id = ?", id)
	if err == nil && n == 0 {
		err = fmt.Errorf("%s %s: %w", table, id, ErrRowGone)
	}
	return err
}

// NotFound turns gorm's not-found into (false, nil).
func NotFound(err error) (bool, error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	return false, err
}
