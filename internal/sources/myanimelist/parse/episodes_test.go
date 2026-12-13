package parse

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadEpisodesMatchesNode(t *testing.T) {
	var golden struct {
		Synopsis string
		Next     string
		Episodes []struct {
			Num   string
			Title string
			Jp    *string
			Aired *string
		}
	}
	castLoadGolden(t, "episodes_21_one_piece.golden.json", &golden)

	doc := castLoadFixture(t, "episodes_21_one_piece.html")
	got, err := ReadEpisodes(doc)
	require.NoError(t, err)
	require.Len(t, got, len(golden.Episodes))
	for i, want := range golden.Episodes {
		ep := got[i]
		assert.Equal(t, want.Num, ep.Number)
		assert.Equal(t, want.Title, castOrEmpty(ep.Title))
		assert.Equal(t, want.Jp, ep.TitleJp)
		if want.Aired == nil {
			assert.Nil(t, ep.Aired)
		} else if assert.NotNil(t, ep.Aired) {
			a := *ep.Aired
			assert.Equal(t, *want.Aired, fmt.Sprintf("%d-%d-%d", a.Year(), int(a.Month()), a.Day()))
		}
		assert.Equal(t, golden.Synopsis, ep.Synopsis)
	}
	assert.Equal(t, time.Date(1999, time.October, 20, 0, 0, 0, 0, time.UTC), *got[0].Aired)

	assert.True(t, HasEpisodePagination(doc))
	next, err := NextEpisodePage(doc)
	require.NoError(t, err)
	assert.Equal(t, golden.Next, castHref(next))
}

func TestReadEpisodes(t *testing.T) {
	str := func(s string) *string { return &s }
	day := func(y int, m time.Month, d int) *time.Time {
		t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return &t
	}
	const h2 = `<h2>Alt</h2><div> Synonyms: X </div>`
	row := func(num, title, jp, aired string) string {
		s := `<table><tr class="episode-list-data">`
		if num != "-" {
			s += `<td class="episode-number">` + num + `</td>`
		}
		s += `<td class="episode-title">`
		if title != "-" {
			s += `<a href="#">` + title + `</a>`
		}
		if jp != "-" {
			s += `<br><span>` + jp + `</span>`
		}
		s += `</td>`
		if aired != "-" {
			s += `<td class="episode-aired">` + aired + `</td>`
		}
		return s + `</tr></table>`
	}

	tests := []struct {
		name    string
		body    string
		want    []Episode
		wantErr string
	}{
		{
			name: "no rows",
			body: `<p>none</p>`,
		},
		{
			name: "duplicate numbers keep the last, in the first's place",
			body: h2 + row("1", "One", "-", "Jan 5, 2001") + row("2", "Two", "-", "N/A") + row("1", "  One   again ", "Ichi  (一)", "Jan 6, 2001"),
			want: []Episode{
				{Number: "1", Title: str("One again"), TitleJp: str("Ichi (一)"), Aired: day(2001, time.January, 6), Synopsis: " Synonyms: X "},
				{Number: "2", Title: str("Two"), Synopsis: " Synonyms: X "},
			},
		},
		{
			name: "no row has a number or date: null, keyed 0",
			body: h2 + row("-", "A", "-", "-"),
			want: []Episode{{Title: str("A"), Synopsis: " Synonyms: X "}},
		},
		{
			name: "no row has a title link: null title",
			body: h2 + row("1", "-", "-", "Jan 5, 2001"),
			want: []Episode{{Number: "1", Aired: day(2001, time.January, 5), Synopsis: " Synonyms: X "}},
		},
		{
			name:    "a row missing a number other rows have fails",
			body:    h2 + row("1", "A", "-", "Jan 5, 2001") + row("-", "B", "-", "Jan 5, 2001"),
			wantErr: `failed to find element matching selector ".episode-number"`,
		},
		{
			name:    "a row missing a title other rows have fails",
			body:    h2 + row("1", "A", "-", "Jan 5, 2001") + row("2", "-", "-", "Jan 5, 2001"),
			wantErr: `failed to find element matching selector ".episode-title a"`,
		},
		{
			name: "a row missing a Japanese title other rows have is null",
			body: h2 + row("1", "A", "ア", "-") + row("2", "B", "-", "-"),
			want: []Episode{
				{Number: "1", Title: str("A"), TitleJp: str("ア"), Synopsis: " Synonyms: X "},
				{Number: "2", Title: str("B"), Synopsis: " Synonyms: X "},
			},
		},
		{
			name:    "rows but no h2",
			body:    row("1", "A", "-", "-"),
			wantErr: "reading 'nextElementSibling'",
		},
		{
			name:    "h2 with nothing after it",
			body:    `<div><h2>x</h2></div>` + row("1", "A", "-", "-"),
			wantErr: "reading 'textContent'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadEpisodes(castDoc(t, tt.body))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNextEpisodePage(t *testing.T) {
	tests := []struct {
		name, body, want, wantErr string
	}{
		{"next link", `<div class="pagination"><a class="link current" href="?o=0">1</a><a class="link" href="/anime/21/x/episode?offset=100">2</a></div>`, "/anime/21/x/episode?offset=100", ""},
		{"last page", `<div class="pagination"><a class="link" href="?o=0">1</a><a class="link current" href="?o=100">2</a></div>`, "", ""},
		{"skip marker after current", `<div class="pagination"><a class="link current" href="?o=0">1</a><span class="skip">&gt;</span></div>`, "", ""},
		{"no current link", `<div class="pagination"><a class="link" href="?o=0">1</a></div>`, "", "nextElementSibling"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NextEpisodePage(castDoc(t, tt.body))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	assert.False(t, HasEpisodePagination(castDoc(t, `<p></p>`)))
}

func TestEpisodeNumber(t *testing.T) {
	tests := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"1", 1, false},
		{" 12\n", 12, false},
		{"", 0, false},
		{"1.5", 0, true},
		{"abc", 0, true},
	}
	for _, tt := range tests {
		got, err := EpisodeNumber(tt.in)
		if tt.wantErr {
			assert.Error(t, err, tt.in)
			continue
		}
		assert.NoError(t, err, tt.in)
		assert.Equal(t, tt.want, got, tt.in)
	}
}

// Expectations are date-fns 2.30's parse(s, 'MMM d, yyyy') + isValid.
func TestParseMALDate(t *testing.T) {
	tests := []struct {
		in   string
		want string // "" for invalid
	}{
		{"Oct 20, 1999", "1999-10-20"},
		{" Oct 20, 1999", ""},
		{"Oct 20, 1999  ", "1999-10-20"},
		{"Oct  20, 1999", ""},
		{"oct 5, 2009", "2009-10-05"},
		{"Sept 5, 2009", ""},
		{"September 5, 2009", ""},
		{"Feb 29, 2001", ""},
		{"Feb 29, 2000", "2000-02-29"},
		{"N/A", ""},
		{"Oct 20,1999", ""},
		{"Oct 20, 99", "0099-10-20"},
		{"Oct 20, 12345", ""},
		{"Oct 0, 1999", ""},
		{"Oct 09, 1999", "1999-10-09"},
		{"Oct 20, 1999x", ""},
		{"Oct 32, 1999", ""},
		{"O 5, 2000", "2000-10-05"},
		{"J 5, 2000", "2000-01-05"},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := ParseMALDate(tt.in)
			if tt.want == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.Format("2006-01-02"))
			assert.Equal(t, time.UTC, got.Location())
		})
	}
}
