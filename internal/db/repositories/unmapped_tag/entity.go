// Package unmapped_tag is the unmapped_tag table: source tags with no alias
// yet, the admin review queue.
package unmapped_tag

import (
	"context"
	"time"
)

type UnmappedTag struct {
	Source           string    `gorm:"column:source;primaryKey"`
	SourceKey        string    `gorm:"column:source_key;primaryKey"`
	Name             string    `gorm:"column:name"`
	FirstSeen        time.Time `gorm:"column:first_seen"`
	LastSeen         time.Time `gorm:"column:last_seen"`
	SeenCount        int       `gorm:"column:seen_count"`
	ExampleMediaKind *string   `gorm:"column:example_media_kind"`
	ExampleMediaID   *string   `gorm:"column:example_media_id"`
}

func (UnmappedTag) TableName() string { return "unmapped_tag" }

// Sighting is one title carrying an unmapped source tag.
type Sighting struct {
	Source, SourceKey, Name string
	MediaKind, MediaID      string
}

type Repository interface {
	// Seen queues the tag, or bumps seen_count and last_seen and refreshes
	// its name and example title when it is queued already.
	Seen(ctx context.Context, s Sighting) error
	Delete(ctx context.Context, source, key string) error
	// Find returns nil when source/key is not queued.
	Find(ctx context.Context, source, key string) (*UnmappedTag, error)
	// List is the queue, most seen first.
	List(ctx context.Context, limit int) ([]UnmappedTag, error)
}
