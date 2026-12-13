// Package myanimelist_link stores MAL URLs and what each resolves to.
package myanimelist_link

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// RecordType is what a link points at.
type RecordType string

const (
	RecordAnime     RecordType = "anime"
	RecordManga     RecordType = "manga"
	RecordCharacter RecordType = "character"
	RecordStaff     RecordType = "staff"
	RecordStudio    RecordType = "studio"
	RecordUser      RecordType = "user"
)

// MyanimelistLink is a row of myanimelist_link. The link is the identity: one
// MAL URL is one record, and the name is a label on it that changes freely.
type MyanimelistLink struct {
	ID   int        `gorm:"column:id;primaryKey;autoIncrement"`
	Type RecordType `gorm:"column:type"`
	Name string     `gorm:"column:name"`
	Link string     `gorm:"column:link"`
	// AnimeID is the legacy target, kept until nothing reads it.
	AnimeID *string `gorm:"column:anime_id"`
	// RecordID is what the link points at, whatever kind of record it is.
	RecordID  *string   `gorm:"column:record_id"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (MyanimelistLink) TableName() string { return "myanimelist_link" }

// Target returns RecordID, falling back to AnimeID.
func (l *MyanimelistLink) Target() string {
	if l == nil {
		return ""
	}
	if l.RecordID != nil && *l.RecordID != "" {
		return *l.RecordID
	}
	if l.AnimeID != nil {
		return *l.AnimeID
	}
	return ""
}

// RowTarget is the anime or work row the link names, for looking that row
// up: record_id when it is a uuid, else anime_id when that is, else "".
// Legacy links can hold ids that are not uuids (which Postgres refuses to
// compare with a uuid column); those name no row.
func (l *MyanimelistLink) RowTarget() string {
	if l == nil {
		return ""
	}
	for _, id := range []*string{l.RecordID, l.AnimeID} {
		if id != nil && IsRowID(*id) {
			return *id
		}
	}
	return ""
}

// IsRowID says id can name an anime or work row (a uuid).
func IsRowID(id string) bool {
	return len(id) == 36 && uuid.Validate(id) == nil
}

// Resolved is what a link resolves to.
type Resolved struct {
	Type     RecordType
	RecordID string
}

// UpsertInput is the fields to write. Empty fields are left as they are.
type UpsertInput struct {
	Type     RecordType
	Name     string
	Link     string
	AnimeID  string
	RecordID string
}

// Repository is myanimelist_link's data access.
type Repository interface {
	// UpsertByLink is Upsert matched on the link, then (anime, manga and
	// staff /people/<id> URLs) on the oldest link of the same type with the
	// same MAL id under another slug form, which is moved to this URL. Never on name+type, so another title's
	// link with the same name (a remake) is never rewritten. previous is
	// the row the updated link named before (its RowTarget; "" for a new
	// link or one that named nothing).
	UpsertByLink(ctx context.Context, in UpsertInput) (saved *MyanimelistLink, previous string, err error)
	FindByLink(ctx context.Context, link string) (*MyanimelistLink, error)
	// Detach clears record_id where it is id, and anime_id where it is id,
	// each on its own (the other column is left as it is), so a link
	// naming only id is an unresolved link again (the URL is kept). It
	// returns how many columns it cleared.
	Detach(ctx context.Context, id string) (int64, error)
	// ResolveByLink returns what a MAL URL resolves to, or nil when it has
	// never been seen or does not resolve yet. Not an error.
	ResolveByLink(ctx context.Context, link string) (*Resolved, error)
	FindAllByType(ctx context.Context, t RecordType) ([]MyanimelistLink, error)
	// TargetsByMalID is the distinct RowTargets of every anime, manga or
	// staff link with that MAL id
	// (https://myanimelist.net/<anime|manga|people>/<id>, with or without
	// the title slug or person's name), oldest link first; nil for other
	// types. Callers take the first
	// whose row exists: an earlier link can name a deleted row.
	TargetsByMalID(ctx context.Context, t RecordType, malID int) ([]Resolved, error)
	// FindNewAnime is anime links created in the last `days` days (min 1).
	FindNewAnime(ctx context.Context, days int) ([]MyanimelistLink, error)
	// AnimeLinksForYear is the MAL URL of every anime whose airing window
	// touches year, ordered by start date.
	AnimeLinksForYear(ctx context.Context, year int) ([]string, error)
	// Upsert matches on the link first, then on name+type; AnimeID is
	// mirrored into RecordID when RecordID is empty.
	Upsert(ctx context.Context, in UpsertInput) (*MyanimelistLink, error)
}

// Alive says whether an anime or work row exists.
type Alive func(ctx context.Context, id string) (bool, error)

// FirstLive is how every caller resolves a MAL id through the recorded
// links: the oldest link for the id (any slug form) whose row alive says
// exists, or "". Callers holding an exact URL check that link first.
func FirstLive(ctx context.Context, r Repository, t RecordType, malID int, alive Alive) (string, error) {
	targets, err := r.TargetsByMalID(ctx, t, malID)
	if err != nil {
		return "", err
	}
	for _, target := range targets {
		ok, err := alive(ctx, target.RecordID)
		if err != nil {
			return "", err
		}
		if ok {
			return target.RecordID, nil
		}
	}
	return "", nil
}
