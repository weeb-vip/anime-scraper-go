package parse

import (
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// Person is what scrapeVoiceActorDetails took from a people page. Nil is the
// Node scraper's null.
type Person struct {
	Image      *string
	Birthday   *string
	BirthPlace *string
	BloodType  *string
	Hobbies    *string
	Summary    *string
}

const personMoreSelector = "div.people-informantion-more"

var (
	// MAL labels the birthplace "Hometown", "Birthplace" or "Birth place".
	rePersonBirthPlace = regexp.MustCompile(`(?i)(?:Birth[` + castJSSpaceClass + `]?place|Hometown):[` + castJSSpaceClass + `]*(` + castJSDot + `+?)<br>`)
	rePersonBloodType  = regexp.MustCompile(`Blood type:[` + castJSSpaceClass + `]*(` + castJSDot + `+?)<br>`)
	rePersonHobbies    = regexp.MustCompile(`Hobbies:[` + castJSSpaceClass + `]*(` + castJSDot + `+?)<br>`)
	// A "Label: value" fact line ahead of the biography.
	rePersonFactLine = regexp.MustCompile(`^[A-Z][A-Za-z ]{0,24}:[` + castJSSpaceClass + `]`)
)

// ReadPerson reads a voice actor's page.
//
// The facts come out of the "more" block's innerHTML by regex, as the Node
// scraper did, so that block is serialised the way a browser's innerHTML is
// (<br>, not <br/>; &nbsp; kept as an entity).
func ReadPerson(doc *goquery.Document) Person {
	p := Person{
		Image:    personNonEmpty(FindAttr(doc, "td.borderClass img", "data-src")),
		Birthday: personBirthday(doc),
	}
	more := doc.Find(personMoreSelector).First()
	if more.Length() == 0 {
		return p
	}
	inner := personInnerHTML(more.Get(0))
	p.BirthPlace = personMatch(rePersonBirthPlace, inner)
	p.BloodType = personMatch(rePersonBloodType, inner)
	p.Hobbies = personMatch(rePersonHobbies, inner)
	p.Summary = personSummary(personInnerText(more))
	return p
}

// personBirthday is the first div.spaceit_pad reading "Birthday: ...", with
// MAL's irregular spacing ("Feb  25, 1989") collapsed.
func personBirthday(doc *goquery.Document) *string {
	var out *string
	doc.Find("div.spaceit_pad").EachWithBreak(func(_ int, el *goquery.Selection) bool {
		text := castTrim(el.Text())
		if !strings.HasPrefix(text, "Birthday:") {
			return true
		}
		v := strings.Join(strings.FieldsFunc(strings.Replace(text, "Birthday:", "", 1), castIsJSSpace), " ")
		out = &v
		return false
	})
	if out != nil && *out == "" {
		return nil
	}
	return out
}

func personMatch(re *regexp.Regexp, s string) *string {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	return personNonEmpty(castTrim(m[1]))
}

// personSummary drops the leading "Label: value" lines (and blank lines) and
// keeps the prose after them.
func personSummary(text string) *string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) {
		line := castTrim(lines[i])
		if line == "" || rePersonFactLine.MatchString(line) {
			i++
			continue
		}
		break
	}
	return personNonEmpty(castTrim(strings.Join(lines[i:], "\n")))
}

func personNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// personVoidElements have no end tag in HTML serialisation.
var personVoidElements = map[string]bool{
	"area": true, "base": true, "basefont": true, "bgsound": true, "br": true, "col": true,
	"embed": true, "frame": true, "hr": true, "img": true, "input": true, "keygen": true,
	"link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// personRawTextElements' text is serialised unescaped.
var personRawTextElements = map[string]bool{
	"style": true, "script": true, "xmp": true, "iframe": true, "noembed": true,
	"noframes": true, "plaintext": true, "noscript": true,
}

var (
	personTextEscaper = strings.NewReplacer("&", "&amp;", " ", "&nbsp;", "<", "&lt;", ">", "&gt;")
	personAttrEscaper = strings.NewReplacer("&", "&amp;", " ", "&nbsp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
)

// personInnerHTML is a browser's element.innerHTML: the HTML fragment serialisation
// algorithm, which differs from html.Render in void tags (<br>) and escaping.
func personInnerHTML(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		personSerialize(&b, c)
	}
	return b.String()
}

func personSerialize(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		if n.Parent != nil && n.Parent.Type == html.ElementNode && personRawTextElements[n.Parent.Data] {
			b.WriteString(n.Data)
		} else {
			b.WriteString(personTextEscaper.Replace(n.Data))
		}
	case html.CommentNode:
		b.WriteString("<!--" + n.Data + "-->")
	case html.ElementNode:
		b.WriteString("<" + n.Data)
		for _, a := range n.Attr {
			name := a.Key
			if a.Namespace != "" {
				name = a.Namespace + ":" + a.Key
			}
			b.WriteString(" " + name + `="` + personAttrEscaper.Replace(a.Val) + `"`)
		}
		b.WriteString(">")
		if personVoidElements[n.Data] {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			personSerialize(b, c)
		}
		b.WriteString("</" + n.Data + ">")
	}
}

// personInnerText is InnerText with the source's own newlines treated as the
// spaces a browser renders them as. InnerText keeps them as line breaks, so
// MAL's "line<br />\nline" came out with a blank line between the two, which
// the browser's innerText does not have.
func personInnerText(s *goquery.Selection) string {
	clone := s.First().Clone()
	for _, n := range clone.Nodes {
		personFlattenNewlines(n)
	}
	return InnerText(clone)
}

func personFlattenNewlines(n *html.Node) {
	if n.Type == html.TextNode && (n.Parent == nil || n.Parent.Data != "pre") {
		n.Data = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(n.Data)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		personFlattenNewlines(c)
	}
}
