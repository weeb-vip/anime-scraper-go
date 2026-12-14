package anilist

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func isCount(r gqlRequest) bool { return strings.Contains(r.Query, "pageInfo { total }") }

func windowKey(r gqlRequest) string {
	return fmt.Sprintf("%v|%v|%v|%v", strings.Contains(r.Query, "startDate: null"), r.Variables["greater"], r.Variables["lesser"], r.Variables["type"])
}

// With the run listening, the full walk counts every window first (one id a
// request, splitting at the cap as the walk would), reports the full count
// as final before it syncs a title, then walks the counted windows: nothing
// is counted twice and no window past the cap is walked.
func TestWalkAllCountsWindowsFirst(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	var reports []expected
	var requestsAt []int
	q := catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true, Expect: func(n int, more bool) {
		reports = append(reports, expected{n, more})
		requestsAt = append(requestsAt, len(fake.requests()))
	}}
	got, err := collect(t, src, q)
	require.NoError(t, err)

	sort.Strings(got)
	assert.Len(t, got, len(fake.titles)-1, "the same titles as the uncounted walk: all but the over-cap day's fifth")
	assert.NotContains(t, got, "14")

	reqs := fake.requests()
	final := len(reports) - 1
	assert.Equal(t, expected{18, false}, reports[final], "the full count, final")
	for i := range final {
		assert.True(t, reports[i].more, "report %d, while counting, is a floor", i)
	}
	for _, r := range reqs[:requestsAt[final]] {
		assert.True(t, isCount(r), "every request before the final count is a count: %s", r.Query)
		assert.Equal(t, 1.0, r.Variables["perPage"])
	}
	counted := map[string]bool{}
	walked := map[string]bool{}
	for _, r := range reqs {
		k := windowKey(r)
		if isCount(r) {
			assert.False(t, counted[k], "window %s counted twice", k)
			counted[k] = true
			continue
		}
		if r.Variables["page"] == 1.0 {
			assert.False(t, walked[k], "window %s walked twice", k)
			walked[k] = true
		}
		assert.True(t, counted[k], "window %s walked without being counted", k)
	}
	assert.False(t, walksWhole2020(reqs), "2020, past the cap, is walked only as its parts")

	out := logs.String()
	assert.Contains(t, out, "Counting AniList titles: 93 windows")
	assert.Contains(t, out, "titles starting in 2020 reach its 4-result cap: counting them as 13 smaller windows")
	assert.Contains(t, out, "Counted 18 AniList anime titles in")
	assert.Equal(t, Problems{Capped: []string{"anime titles starting on 2020-03-01"}}, src.Problems(), "the over-cap single date still Warns")
}

func TestYearCountsWindowsFirst(t *testing.T) {
	fake, src, _ := fullWalkFake(t)
	got, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, Year: 2020})
	assert.Len(t, got, 10)
	assert.Equal(t, expected{10, false}, reports[len(reports)-1])
	assert.False(t, walksWhole2020(fake.requests()), "the year itself is past the cap: walked only as its parts")
}

func walksWhole2020(reqs []gqlRequest) bool {
	for _, r := range reqs {
		if !isCount(r) && r.Variables["greater"] == 20199999.0 && r.Variables["lesser"] == 20210000.0 {
			return true
		}
	}
	return false
}

// A count that fails falls back to counting as the walk goes: the run still
// syncs everything, and the floors sent while counting never go back down.
func TestWalkAllFallsBackWhenACountFails(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	fake.fail = func(r gqlRequest) int {
		if isCount(r) && r.Variables["greater"] == 19849999.0 {
			return http.StatusInternalServerError
		}
		return 0
	}
	got, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	assert.Len(t, got, len(fake.titles)-1)
	assert.Contains(t, logs.String(), "Could not count AniList's anime titles up front")
	assert.Equal(t, expected{18, false}, reports[len(reports)-1])
	for i := 1; i < len(reports); i++ {
		assert.GreaterOrEqual(t, reports[i].n, reports[i-1].n, "report %d", i)
	}
	assert.Empty(t, src.Problems().Skipped, "the failed count skipped nothing")
}

// Nobody listening (no Expect): no counting, the walk as it always was.
func TestWalkAllWithoutExpectDoesNotCount(t *testing.T) {
	fake, src, _ := fullWalkFake(t)
	_, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	for _, r := range fake.requests() {
		assert.False(t, isCount(r))
	}
	assert.True(t, walksWhole2020(fake.requests()), "uncounted, 2020 is walked whole first, then split")
}
