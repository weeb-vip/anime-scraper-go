// Package parse reads MAL pages. Pure functions over goquery documents, so
// every one can be tested against a saved page.
package parse

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// FindText is the textContent of the first element matching sel, or "" when
// none does: the Node scraper's ClusterManager.pageFindOne(page, sel,
// 'textContent').
func FindText(s interface {
	Find(string) *goquery.Selection
}, sel string) string {
	m := s.Find(sel).First()
	if m.Length() == 0 {
		return ""
	}
	return m.Text()
}

// FindAttr is an attribute of the first element matching sel, or "".
func FindAttr(s interface {
	Find(string) *goquery.Selection
}, sel, attr string) string {
	v, _ := s.Find(sel).First().Attr(attr)
	return v
}

// Exists says whether anything matches sel.
func Exists(s interface {
	Find(string) *goquery.Selection
}, sel string) bool {
	return s.Find(sel).Length() > 0
}

var blockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "div": true,
	"dl": true, "dd": true, "dt": true, "fieldset": true, "figcaption": true, "figure": true,
	"footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true,
	"h6": true, "header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true,
	"p": true, "pre": true, "section": true, "table": true, "tr": true, "ul": true,
}

// InnerText approximates the browser's innerText for server-rendered markup:
// <br> and block boundaries become line breaks, runs of spaces collapse, and
// script/style content is dropped. Use it where the Node scraper read
// innerText rather than textContent -- the two differ exactly in line breaks,
// which some parsers split on.
func InnerText(s *goquery.Selection) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			// Source newlines are whitespace to the browser; only <br> and
			// block boundaries break lines.
			b.WriteString(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(n.Data))
			return
		case html.ElementNode:
			switch n.Data {
			case "script", "style", "noscript", "template":
				return
			case "br":
				b.WriteString("\n")
				return
			}
		}
		block := n.Type == html.ElementNode && blockElements[n.Data]
		if block {
			b.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if block {
			b.WriteString("\n")
		}
	}
	for _, n := range s.Nodes {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}

	lines := strings.Split(b.String(), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(strings.ReplaceAll(line, " ", " ")), " ")
		out = append(out, line)
	}
	// Collapse the blank lines block boundaries leave behind, as the browser
	// does, keeping single breaks.
	text := strings.Join(out, "\n")
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return strings.Trim(text, "\n")
}
