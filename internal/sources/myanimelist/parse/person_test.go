package parse

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadPersonMatchesNode(t *testing.T) {
	var golden struct {
		Image, Birthday, BirthPlace, BloodType, Hobbies, Summary *string
	}
	castLoadGolden(t, "person_118_hiroshi_kamiya.golden.json", &golden)

	got := ReadPerson(castLoadFixture(t, "person_118_hiroshi_kamiya.html"))
	assert.Equal(t, golden.Image, got.Image)
	assert.Equal(t, golden.Birthday, got.Birthday)
	assert.Equal(t, golden.BirthPlace, got.BirthPlace)
	assert.Equal(t, golden.BloodType, got.BloodType)
	assert.Equal(t, golden.Hobbies, got.Hobbies)
	assert.Equal(t, castOrEmpty(golden.Summary), castOrEmpty(got.Summary))

	assert.Equal(t, "Jan 28, 1975", castOrEmpty(got.Birthday))
	assert.Equal(t, "Matsudo, Chiba Prefecture, Japan", castOrEmpty(got.BirthPlace))
	assert.Equal(t, "A", castOrEmpty(got.BloodType))
}

func TestReadPerson(t *testing.T) {
	str := func(s string) *string { return &s }
	tests := []struct {
		name string
		body string
		want Person
	}{
		{
			name: "every fact, hometown spelling",
			body: `<table><tr><td class="borderClass"><img data-src="https://cdn/x.jpg" src="y"></td></tr></table>
<div class="spaceit_pad"><span class="dark_text">Birthday:</span> Feb  25,
 1989</div>
<div class="people-informantion-more">Hometown: Tokyo, Japan <br />
Blood type: AB<br />
Hobbies: Cooking &amp; "reading"<br />
<br />
Prose line one.<br />
Second: line keeps its label.</div>`,
			want: Person{
				Image:      str("https://cdn/x.jpg"),
				Birthday:   str("Feb 25, 1989"),
				BirthPlace: str("Tokyo, Japan"),
				BloodType:  str("AB"),
				Hobbies:    str(`Cooking &amp; "reading"`),
				Summary:    str("Prose line one.\nSecond: line keeps its label."),
			},
		},
		{
			name: "birth place with a space, any case; blood type label is case sensitive",
			body: `<div class="people-informantion-more">birth PLACE: Osaka<br>blood type: O<br></div>`,
			// Lower-case labels are not fact lines either, so they stay in the summary.
			want: Person{BirthPlace: str("Osaka"), Summary: str("birth PLACE: Osaka\nblood type: O")},
		},
		{
			name: "facts only: no summary",
			body: `<div class="people-informantion-more">Height: 160 cm<br>Twitter: @x<br></div>`,
		},
		{
			name: "a fact as the last line has no <br> and is not matched",
			body: `<div class="people-informantion-more">Blood type: B</div>`,
		},
		{
			name: "image without data-src is null, src is not read",
			body: `<table><tr><td class="borderClass"><img src="y.jpg"></td></tr></table>`,
		},
		{
			name: "an empty birthday is null",
			body: `<div class="spaceit_pad">Birthday:   </div><div class="spaceit_pad">Birthday: Jan 1, 2000</div>`,
		},
		{
			name: "&nbsp; stays an entity in innerHTML",
			body: `<div class="people-informantion-more">Hobbies: a&nbsp;b<br></div>`,
			want: Person{Hobbies: str("a&nbsp;b")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ReadPerson(castDoc(t, tt.body)))
		})
	}
}

func TestPersonInnerHTML(t *testing.T) {
	doc := castDoc(t, `<div id="x">a<br/>b <i class="q" title='say "hi" &amp; <go>'>it&#039;s</i><img src="a.png"><!-- c --><script>if (a < b) {}</script>&lt;&gt;&nbsp;</div>`)
	got := personInnerHTML(doc.Find("#x").Get(0))
	assert.Equal(t, `a<br>b <i class="q" title="say &quot;hi&quot; &amp; &lt;go&gt;">it's</i><img src="a.png"><!-- c --><script>if (a < b) {}</script>&lt;&gt;&nbsp;`, got)
}
