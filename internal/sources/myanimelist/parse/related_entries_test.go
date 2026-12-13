package parse

import (
	"reflect"
	"testing"
)

// The two shapes that decide whether linking from the manga side is correct,
// from the real pages:
//
//	Hellsing      /manga/267  -- an original manga, adapted twice
//	Spice & Wolf  /manga/3299 -- a manga that is itself an adaptation of a
//	                             light novel, and lists that novel's anime
//
// Both list anime under "Adaptation". Only Hellsing's are adaptations of it.

func relEntry(relation, href, title, recordType string) AdaptationEntry {
	kind := ""
	if m := reParen.FindStringSubmatch(relation); m != nil {
		kind = m[1]
	}
	return AdaptationEntry{Relation: relation, Kind: kind, Href: href, Title: title, RecordType: recordType}
}

var hellsingEntries = []AdaptationEntry{
	relEntry("Prequel (Manga)", "https://myanimelist.net/manga/751/Hellsing__The_Dawn", "Hellsing: The Dawn", "manga"),
	relEntry("Adaptation (TV)", "https://myanimelist.net/anime/270/Hellsing", "Hellsing", "anime"),
	relEntry("Adaptation (OVA)", "https://myanimelist.net/anime/777/Hellsing_Ultimate", "Hellsing Ultimate", "anime"),
}

var spiceAndWolfManga = []AdaptationEntry{
	relEntry("Adaptation (Light Novel)", "https://myanimelist.net/manga/9115/Ookami_to_Koushinryou", "Ookami to Koushinryou", "manga"),
	relEntry("Adaptation (TV)", "https://myanimelist.net/anime/2966/Ookami_to_Koushinryou", "Ookami to Koushinryou", "anime"),
	relEntry("Adaptation (OVA)", "https://myanimelist.net/anime/5341/Ookami_to_Koushinryou_II", "Ookami to Koushinryou II", "anime"),
	relEntry("Adaptation (TV)", "https://myanimelist.net/anime/51122/Ookami_to_Koushinryou__Merchant_Meets", "Merchant Meets the Wise Wolf", "anime"),
}

func relHrefs(entries []AdaptationEntry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Href)
	}
	return out
}

func TestPickAnimeAdaptations(t *testing.T) {
	t.Run("returns every anime adapted from the work, not just the first", func(t *testing.T) {
		want := []string{"https://myanimelist.net/anime/270/Hellsing", "https://myanimelist.net/anime/777/Hellsing_Ultimate"}
		if got := relHrefs(PickAnimeAdaptations(hellsingEntries)); !reflect.DeepEqual(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("ignores manga entries, including the prequel", func(t *testing.T) {
		for _, e := range PickAnimeAdaptations(hellsingEntries) {
			if e.RecordType != "anime" {
				t.Errorf("picked %+v", e)
			}
		}
	})

	t.Run("de-duplicates the entry MAL renders in both layouts", func(t *testing.T) {
		doubled := append(append([]AdaptationEntry{}, hellsingEntries...), hellsingEntries...)
		if got := PickAnimeAdaptations(doubled); len(got) != 2 {
			t.Errorf("got %d, want 2", len(got))
		}
	})

	t.Run("returns candidates it cannot vouch for, leaving the guard to decide", func(t *testing.T) {
		if got := PickAnimeAdaptations(spiceAndWolfManga); len(got) != 3 {
			t.Errorf("got %d, want 3", len(got))
		}
	})
}

func TestSourceMatchesWorkType(t *testing.T) {
	cases := []struct {
		name             string
		source, workType string
		want             bool
	}{
		{"manga anime to a manga", "Manga", "Manga", true},
		{"light novel anime refused for the manga of the series", "Light novel", "Manga", false},
		{"light novel anime to the light novel", "Light novel", "Light Novel", true},
		{"light novel is not a novel", "Light novel", "Novel", false},
		{"novel is not a light novel", "Novel", "Light Novel", false},
		{"manga to manhwa", "Manga", "Manhwa", true},
		{"web manga to manga", "Web manga", "Manga", true},
		{"4-koma manga to manga", "4-koma manga", "Manga", true},
		{"manga to one-shot", "Manga", "One-shot", true},
		{"visual novel is not manga", "Visual novel", "Manga", false},
		{"visual novel is not a novel", "Visual novel", "Novel", false},
		{"unknown source", "", "Manga", false},
		{"unknown work type", "Manga", "", false},
		{"both unknown", "", "", false},
		{"original", "Original", "Manga", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SourceMatchesWorkType(tc.source, tc.workType); got != tc.want {
				t.Errorf("SourceMatchesWorkType(%q, %q) = %v, want %v", tc.source, tc.workType, got, tc.want)
			}
		})
	}
}

func TestPickSourceAdaptation(t *testing.T) {
	cases := []struct {
		name    string
		entries []AdaptationEntry
		source  string
		want    string // href, "" for nil
	}{
		{
			name:    "answers with a manga when reading an anime page",
			entries: []AdaptationEntry{relEntry("Adaptation (Manga)", "https://myanimelist.net/manga/267/Hellsing", "Hellsing", "manga")},
			source:  "Manga",
			want:    "https://myanimelist.net/manga/267/Hellsing",
		},
		{name: "does not mistake a prequel for the adapted work", entries: hellsingEntries, source: "Manga"},
		{name: "never returns an anime entry", entries: hellsingEntries[1:], source: "Manga"},
		{
			name: "uses the sidebar Source to choose between two adaptations",
			entries: []AdaptationEntry{
				relEntry("Adaptation (Manga)", "https://myanimelist.net/manga/3299/Ookami", "manga", "manga"),
				relEntry("Adaptation (Light Novel)", "https://myanimelist.net/manga/9115/Ookami", "light novel", "manga"),
			},
			source: "Light novel",
			want:   "https://myanimelist.net/manga/9115/Ookami",
		},
		{
			name: "returns nil rather than guessing when nothing decides",
			entries: []AdaptationEntry{
				relEntry("Adaptation (Manga)", "https://myanimelist.net/manga/1/A", "A", "manga"),
				relEntry("Adaptation (Manga)", "https://myanimelist.net/manga/2/B", "B", "manga"),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PickSourceAdaptation(tc.entries, tc.source)
			gotHref := ""
			if got != nil {
				gotHref = got.Href
			}
			if gotHref != tc.want {
				t.Errorf("got %q, want %q", gotHref, tc.want)
			}
		})
	}
}

func TestReadAdaptations_MangaPage(t *testing.T) {
	entries := ReadAdaptations(mangaFixture(t, "manga-267-hellsing.html"))

	// Tiles first, then the table rows.
	want := []AdaptationEntry{
		relEntry("Prequel (Manga)", "https://myanimelist.net/manga/751/Hellsing__The_Dawn", "Hellsing: The Dawn", "manga"),
		relEntry("Adaptation (TV)", "https://myanimelist.net/anime/270/Hellsing", "Hellsing", "anime"),
		relEntry("Adaptation (OVA)", "https://myanimelist.net/anime/777/Hellsing_Ultimate", "Hellsing Ultimate", "anime"),
		relEntry("Alternative Version", "https://myanimelist.net/manga/9760/Hellsing", "Hellsing", "manga"),
		relEntry("Character", "https://myanimelist.net/manga/839/Coyote__Hangyaku_no_Resistance", "Coyote: Hangyaku no Resistance", "manga"),
	}
	if !reflect.DeepEqual(entries, want) {
		t.Errorf("ReadAdaptations =\n%+v\nwant\n%+v", entries, want)
	}
	if got := relHrefs(PickAnimeAdaptations(entries)); !reflect.DeepEqual(got, relHrefs(want[1:3])) {
		t.Errorf("PickAnimeAdaptations = %q", got)
	}
}
