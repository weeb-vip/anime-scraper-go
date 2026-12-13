package parse

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// characterHeaders are where a character page has put the name over the
// years, in the order the Node scraper tried them.
var characterHeaders = []string{"h2.normal_header", "h1.title-name", ".h1_bold_none"}

// CharacterPage is what scrapeCharacterDetails took from a character's page.
type CharacterPage struct {
	// Title is the Japanese name: the bracketed part of the header, e.g.
	// "エドワード・エルリック" from "Edward Elric (エドワード・エルリック)".
	Title *string
	// Summary is the first text after the header, nil when the page says
	// "No biography..." or has no header. It can be "" (a header with no
	// text after it), which the Node scraper wrote as such.
	Summary *string
}

// ReadCharacterPage reads a character page. characterName is the name the
// cast list gave; it is the fallback header and, when the header says exactly
// that, there is no Japanese name to split off.
func ReadCharacterPage(doc *goquery.Document, characterName string) CharacterPage {
	return CharacterPage{
		Title:   characterTitle(characterFullName(doc, characterName), characterName),
		Summary: characterSummary(doc),
	}
}

// characterFullName is the first header with any text, else characterName.
func characterFullName(doc *goquery.Document, characterName string) string {
	for _, sel := range characterHeaders {
		if t := FindText(doc, sel); t != "" {
			return t
		}
	}
	return characterName
}

// characterTitle is `fullName.split('(')[1]` without brackets, trimmed.
func characterTitle(fullName, characterName string) *string {
	if fullName == "" || fullName == characterName {
		return nil
	}
	parts := strings.Split(fullName, "(")
	if len(parts) < 2 {
		return nil
	}
	jp := castTrim(strings.NewReplacer("(", "", ")", "").Replace(parts[1]))
	if jp == "" {
		return nil
	}
	return &jp
}

// characterSummary is the text node following the first header element that
// exists (unlike the name, an empty header still counts here).
func characterSummary(doc *goquery.Document) *string {
	var header *html.Node
	for _, sel := range characterHeaders {
		if m := doc.Find(sel).First(); m.Length() > 0 {
			header = m.Get(0)
			break
		}
	}
	if header == nil {
		return nil
	}
	node := header.NextSibling
	for node != nil && node.Type != html.TextNode {
		node = node.NextSibling
	}
	text := ""
	if node != nil {
		text = castTrim(node.Data)
	}
	if strings.HasPrefix(text, "No biography") {
		return nil
	}
	return &text
}
