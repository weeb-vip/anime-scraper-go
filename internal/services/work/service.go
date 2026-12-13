// Package work is the business logic over the work tables.
package work

import (
	"context"

	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
)

// How UpsertFromMyAnimeList found its work.
const (
	MatchedByExternalID = "external_id"
	MatchedByLink       = "myanimelist_link"
	MatchedByMalID      = "mal_id"
	MatchedByNone       = "created"
)

// WorkUpsert is what UpsertFromMyAnimeList wrote.
type WorkUpsert struct {
	Work *workrepo.Work
	// Created: this call inserted the work (never true for one that
	// existed, even one another worker inserted since the match).
	Created   bool
	MatchedBy string
	// MalIDHeldBy is another work that already holds the MAL id (unique);
	// the matched work was updated without it.
	MalIDHeldBy string
	// PreviousMalID is a matched work's mal_id before this write (nil when
	// it had none, or the work is new), so a caller can put it back.
	PreviousMalID *int
}

type WorkServiceImpl interface {
	Upsert(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error)
	// UpsertFromMyAnimeList is the MAL manga scrape's write: matched by id
	// (external_id, the manga link, mal_id), with skipOnUpdate columns left
	// out of a write to an existing work.
	UpsertFromMyAnimeList(ctx context.Context, w *workrepo.Work, malURL string, skipOnUpdate []string) (*WorkUpsert, error)
	// RecordLink points the MAL manga link at workID, matched on the URL
	// (then the same MAL id under another slug form). It returns another
	// existing work the link named before, "" when none.
	RecordLink(ctx context.Context, name, malURL, workID string) (repointedFrom string, err error)
	FindByMalID(ctx context.Context, malID int) (*workrepo.Work, error)
	FindByID(ctx context.Context, id string) (*workrepo.Work, error)
	// Delete removes a work this scrape just created and nothing refers to.
	Delete(ctx context.Context, id string) error
	// Create inserts a new work with a fresh id (no mal_id matching: the
	// catalog merge has already looked).
	Create(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error)
	// UpdateFields sets exactly cols (column name to value) on the work.
	UpdateFields(ctx context.Context, id string, cols map[string]any) error
	// RestoreMalID puts back the mal_id a work had before a scrape wrote
	// malID to it (prev; nil for none), only while it is still malID, so
	// the work external_id names can take malID (unique index). See
	// workrepo.Repository.RestoreMalID: a held prev leaves NULL, with a
	// Reason for an Info line, never an error.
	RestoreMalID(ctx context.Context, id string, malID int, prev *int) (workrepo.MalIDRestore, error)
	// LinkCharacter records that a shared character appears in the work.
	// An empty role is stored as "Unknown".
	LinkCharacter(ctx context.Context, workID, characterID, characterName, role string) error
}
