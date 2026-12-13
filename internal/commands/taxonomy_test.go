package commands

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
)

type fakeTaxonomy struct {
	taxonomysvc.TaxonomyServiceImpl
	loads, retags int
}

func (f *fakeTaxonomy) LoadSeed(context.Context) (taxonomysvc.LoadResult, error) {
	f.loads++
	return taxonomysvc.LoadResult{Tags: 3, Aliases: 5}, nil
}

func (f *fakeTaxonomy) RetagAll(context.Context) (int, error) {
	f.retags++
	return 12, nil
}

func TestTaxonomyCommands(t *testing.T) {
	ft := &fakeTaxonomy{}
	var logs bytes.Buffer
	newAppHook = func(context.Context) (*app, error) {
		return &app{log: logger.NewWithClock(logger.LevelDebug, &logs, time.Now), tags: ft, taxonomy: ft}, nil
	}
	t.Cleanup(func() { newAppHook = nil; exitCode = 0 })

	assert.Equal(t, 0, Execute([]string{"taxonomy", "load"}))
	assert.Equal(t, 1, ft.loads)
	assert.Contains(t, logs.String(), "3 new tags")

	assert.Equal(t, 0, Execute([]string{"taxonomy", "retag"}))
	assert.Equal(t, 1, ft.retags)
	assert.Contains(t, logs.String(), "Retagged 12 titles")
}
