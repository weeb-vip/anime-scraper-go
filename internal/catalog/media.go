package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/catalogdata"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Data is the catalog's own tables (external_id, source_record,
// field_provenance).
type Data = catalogdata.CatalogDataServiceImpl

// Seed is what a new row is created with before the merge fills it.
type Seed struct {
	MalID                         *int
	Type                          *string
	TitleRomaji, TitleEn, TitleJp *string
}

// MediaStore is our anime and work rows, as the matcher and merger see them.
type MediaStore interface {
	// FindByMalID is our title for a MAL id: the oldest recorded MAL link
	// whose row exists (linkrepo.FirstLive), then the oldest row with that
	// mal_id; or "".
	FindByMalID(ctx context.Context, kind taxonomy.MediaKind, malID int) (string, error)
	// Current is the row's mergeable values; an error when there is no row.
	Current(ctx context.Context, kind taxonomy.MediaKind, id string) (Values, error)
	// Create inserts a new row. When another row holds seed.MalID (both
	// anime.mal_id and work.mal_id are unique) the error wraps
	// ErrMalIDTaken; inside a transaction the failed insert is rolled back
	// to a savepoint, so the transaction goes on.
	Create(ctx context.Context, kind taxonomy.MediaKind, seed Seed) (string, error)
	// Update sets exactly cols (column name to value).
	Update(ctx context.Context, kind taxonomy.MediaKind, id string, cols map[string]any) error
}

// ErrMalIDTaken is MediaStore.Create's error when another row holds the
// seeded mal_id.
var ErrMalIDTaken = errors.New("catalog: mal_id held by another row")

// malIDTaken wraps ErrMalIDTaken around either repository's mal_id error.
func malIDTaken(err error) error {
	if errors.Is(err, animerepo.ErrMalIDTaken) || errors.Is(err, workrepo.ErrMalIDTaken) {
		return fmt.Errorf("%w: %w", ErrMalIDTaken, err)
	}
	return err
}

// ServiceMedia is the MediaStore over the anime, work and link services.
type ServiceMedia struct {
	Anime anime.AnimeServiceImpl
	Works work.WorkServiceImpl
	Links links.LinkServiceImpl
}

func (m *ServiceMedia) FindByMalID(ctx context.Context, kind taxonomy.MediaKind, malID int) (string, error) {
	linkType := linkrepo.RecordAnime
	if kind == taxonomy.MediaWork {
		linkType = linkrepo.RecordManga
	}
	// No exact URL here: the oldest link whose row exists (a link can
	// name a row since deleted by deduplicate), as the MAL scrape does once
	// its exact URL has missed.
	id, err := m.Links.LiveMalIDTarget(ctx, linkType, malID, func(ctx context.Context, id string) (bool, error) {
		return m.exists(ctx, kind, id)
	})
	if err != nil || id != "" {
		return id, err
	}
	if kind == taxonomy.MediaWork {
		w, err := m.Works.FindByMalID(ctx, malID)
		if err != nil || w == nil {
			return "", err
		}
		return w.ID, nil
	}
	a, err := m.Anime.FindByMalID(ctx, malID)
	if err != nil || a == nil {
		return "", err
	}
	return a.ID, nil
}

func (m *ServiceMedia) exists(ctx context.Context, kind taxonomy.MediaKind, id string) (bool, error) {
	if !linkrepo.IsRowID(id) {
		return false, nil
	}
	if kind == taxonomy.MediaWork {
		w, err := m.Works.FindByID(ctx, id)
		return w != nil, err
	}
	a, err := m.Anime.FindByID(ctx, id)
	return a != nil, err
}

func (m *ServiceMedia) Current(ctx context.Context, kind taxonomy.MediaKind, id string) (Values, error) {
	v := Values{}
	if kind == taxonomy.MediaWork {
		w, err := m.Works.FindByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if w == nil {
			return nil, fmt.Errorf("work %s not found", id)
		}
		putString(v, FieldTitleRomaji, w.TitleRomaji)
		putString(v, FieldTitleEn, w.TitleEn)
		putString(v, FieldTitleNative, w.TitleJp)
		putString(v, FieldSynopsis, w.Synopsis)
		putTime(v, FieldStartDate, w.PublishedFrom)
		putTime(v, FieldEndDate, w.PublishedTo)
		putString(v, FieldStatus, w.Status)
		putInt(v, FieldChapters, w.Chapters)
		putInt(v, FieldVolumes, w.Volumes)
		putImage(v, w.ImageURL)
		return v, nil
	}
	a, err := m.Anime.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fmt.Errorf("anime %s not found", id)
	}
	putString(v, FieldTitleRomaji, a.TitleRomaji)
	putString(v, FieldTitleEn, a.TitleEn)
	putString(v, FieldTitleNative, a.TitleJp)
	putString(v, FieldSynopsis, a.Synopsis)
	putTime(v, FieldStartDate, a.StartDate)
	putTime(v, FieldEndDate, a.EndDate)
	putString(v, FieldStatus, a.Status)
	putInt(v, FieldEpisodes, a.Episodes)
	putString(v, FieldDuration, a.Duration)
	putImage(v, a.ImageURL)
	putString(v, FieldSourceWork, a.SourceWorkID)
	return v, nil
}

func (m *ServiceMedia) Create(ctx context.Context, kind taxonomy.MediaKind, seed Seed) (string, error) {
	if kind == taxonomy.MediaWork {
		t := workrepo.TypeManga
		if seed.Type != nil {
			t = workrepo.Type(*seed.Type)
		}
		w, err := m.Works.Create(ctx, &workrepo.Work{
			MalID: seed.MalID, Type: &t,
			TitleRomaji: seed.TitleRomaji, TitleEn: seed.TitleEn, TitleJp: seed.TitleJp,
		})
		if err != nil {
			return "", malIDTaken(err)
		}
		return w.ID, nil
	}
	a, err := m.Anime.Create(ctx, &animerepo.Anime{
		MalID: seed.MalID, Type: seed.Type,
		TitleRomaji: seed.TitleRomaji, TitleEn: seed.TitleEn, TitleJp: seed.TitleJp,
	})
	if err != nil {
		return "", malIDTaken(err)
	}
	return a.ID, nil
}

func (m *ServiceMedia) Update(ctx context.Context, kind taxonomy.MediaKind, id string, cols map[string]any) error {
	if len(cols) == 0 {
		return nil
	}
	if kind == taxonomy.MediaWork {
		return m.Works.UpdateFields(ctx, id, cols)
	}
	return m.Anime.UpdateFields(ctx, id, cols)
}

func putString(v Values, f Field, s *string) {
	if s != nil && *s != "" {
		v[f] = *s
	}
}

func putInt(v Values, f Field, n *int) {
	if n != nil && *n != 0 {
		v[f] = *n
	}
}

func putTime(v Values, f Field, t *time.Time) {
	if t != nil && !t.IsZero() {
		v[f] = *t
	}
}

func putImage(v Values, u *string) {
	if u != nil && *u != "" {
		v[FieldImage] = Image{URL: *u}
	}
}
