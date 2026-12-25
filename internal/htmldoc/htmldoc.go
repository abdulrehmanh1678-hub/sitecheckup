// Package htmldoc turns an HTML page into the facts the audit rules need:
// titles, headings, links, images, forms and the names a screen reader would
// announce. It reads the markup as delivered and does not run JavaScript.
package htmldoc

import (
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Document is everything the audit knows about one page's markup.
type Document struct {
	Titles          []string
	Descriptions    []string
	Lang            string
	Viewport        string
	HasViewport     bool
	Robots          string // lower-cased content of <meta name="robots">
	Policy          string // content security policy set by the page itself, in <meta http-equiv>
	Canonicals      []string
	OpenGraph       map[string]string
	StructuredData  int
	Headings        []Heading
	Links           []Link
	Images          []Image
	Scripts         []Script
	Stylesheets     []string
	Icons           []string
	Frames          []Frame
	Forms           []Form
	UnlabelledInput []string // snippets of form fields with no label
	NamelessButtons []string // snippets of buttons with no name
	Anchors         map[string]bool
	DuplicateIDs    []string
	Words           int
	Elements        int
	ScriptBuilt     bool // a script fills the page in, so the markup is only its frame
}

// Heading is an h1 to h6 in document order.
type Heading struct {
	Level int
	Text  string
}

// Link is an <a href>.
type Link struct {
	Href     string // as written
	URL      string // absolute, or "" when it is not an http(s) address
	Name     string // what a screen reader would announce
	NoFollow bool
	Hidden   bool
	Snippet  string
}

// Image is an <img>.
type Image struct {
	Src     string
	URL     string
	HasAlt  bool
	Hidden  bool // decorative: role=presentation, aria-hidden or named by ARIA
	Sized   bool // has width and height, so it does not shift the layout
	Snippet string
}

// Script is an external <script src>.
type Script struct {
	URL      string
	Blocking bool // in <head> with neither async, defer nor type=module
}

// Frame is an <iframe>.
type Frame struct {
	URL     string
	Titled  bool
	Snippet string
}

// Form is a <form>.
type Form struct {
	Action      string // absolute
	HasPassword bool
}

// Parse reads a page that was served from base. Relative addresses are
// resolved against it, or against <base href> when the page has one.
func Parse(r io.Reader, base *url.URL) (*Document, error) {
	root, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	p := &parser{
		doc:    &Document{OpenGraph: map[string]string{}, Anchors: map[string]bool{}},
		base:   base,
		byID:   map[string]*html.Node{},
		labels: map[string]bool{},
	}
	p.index(root)
	p.walk(root, state{})
	body := findBody(root)
	if body != nil {
		p.doc.Words = len(strings.Fields(visibleText(body)))
		p.doc.ScriptBuilt = p.scriptBuilt(body)
	}
	return p.doc, nil
}

// scriptBuilt recognises a page whose content arrives with JavaScript: it runs
// a script, has little text and no main heading, and either tells visitors
// without JavaScript that they need it or holds an empty box to fill.
func (p *parser) scriptBuilt(body *html.Node) bool {
	if len(p.doc.Scripts) == 0 || p.doc.Words >= 100 {
		return false
	}
	for _, h := range p.doc.Headings {
		if h.Level == 1 && h.Text != "" {
			return false
		}
	}
	found := false
	var look func(*html.Node)
	look = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Noscript:
				// The parser keeps what is inside <noscript> as text, tags and all.
				found = found || strings.Contains(strings.ToLower(rawText(n)), "javascript")
				return
			case atom.Div, atom.Main, atom.Section:
				// An app's empty root. With more text than this around it, the box is a detail of the page.
				found = found || p.doc.Words < 20 && attr(n, "id") != "" && n.FirstChild == nil
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			look(c)
		}
	}
	look(body)
	return found
}

type parser struct {
	doc    *Document
	base   *url.URL
	byID   map[string]*html.Node
	labels map[string]bool // ids that a <label for> with text points at
	based  bool
	form   *Form
}

type state struct {
	inHead, inLabel, hidden bool
}

// index makes a first pass for facts that may come after they are needed:
// ids, labels and <base>.
func (p *parser) index(n *html.Node) {
	if n.Type == html.ElementNode {
		if id := attr(n, "id"); id != "" {
			if _, seen := p.byID[id]; seen {
				if !contains(p.doc.DuplicateIDs, id) {
					p.doc.DuplicateIDs = append(p.doc.DuplicateIDs, id)
				}
			} else {
				p.byID[id] = n
			}
			p.doc.Anchors[id] = true
		}
		switch n.DataAtom {
		case atom.A:
			if name := attr(n, "name"); name != "" {
				p.doc.Anchors[name] = true
			}
		case atom.Label:
			if target := attr(n, "for"); target != "" && visibleText(n) != "" {
				p.labels[target] = true
			}
		case atom.Base:
			if href := attr(n, "href"); href != "" && !p.based {
				if u, err := p.base.Parse(strings.TrimSpace(href)); err == nil {
					p.base, p.based = u, true
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.index(c)
	}
}

func (p *parser) walk(n *html.Node, s state) {
	if n.Type == html.ElementNode {
		p.doc.Elements++
		if isHidden(n) {
			s.hidden = true
		}
		p.element(n, s)
		switch n.DataAtom {
		case atom.Head:
			s.inHead = true
		case atom.Label:
			s.inLabel = s.inLabel || visibleText(n) != ""
		case atom.Form:
			outer := p.form
			p.doc.Forms = append(p.doc.Forms, Form{Action: p.resolve(attr(n, "action"))})
			index := len(p.doc.Forms) - 1
			form := p.doc.Forms[index]
			p.form = &form
			p.children(n, s)
			p.doc.Forms[index] = form
			p.form = outer
			return
		case atom.Noscript, atom.Template:
			return // shown only without scripting, or never
		case atom.Svg:
			return // svg has its own <title> and <a>
		}
	}
	p.children(n, s)
}

func (p *parser) children(n *html.Node, s state) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.walk(c, s)
	}
}

func (p *parser) element(n *html.Node, s state) {
	d := p.doc
	switch n.DataAtom {
	case atom.Html:
		d.Lang = strings.TrimSpace(attr(n, "lang"))
	case atom.Title:
		d.Titles = append(d.Titles, collapse(rawText(n)))
	case atom.Meta:
		p.meta(n, s.inHead)
	case atom.Link:
		p.link(n)
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		if !s.hidden {
			d.Headings = append(d.Headings, Heading{Level: int(n.Data[1] - '0'), Text: p.name(n)})
		}
	case atom.A:
		href, ok := lookup(n, "href")
		if !ok {
			return
		}
		d.Links = append(d.Links, Link{
			Href:     strings.TrimSpace(href),
			URL:      p.resolve(href),
			Name:     p.name(n),
			NoFollow: hasToken(attr(n, "rel"), "nofollow"),
			Hidden:   s.hidden,
			Snippet:  snippet(n),
		})
	case atom.Img:
		_, hasAlt := lookup(n, "alt")
		role := strings.ToLower(attr(n, "role"))
		d.Images = append(d.Images, Image{
			Src:     attr(n, "src"),
			URL:     p.resolve(attr(n, "src")),
			HasAlt:  hasAlt,
			Hidden:  s.hidden || role == "presentation" || role == "none" || p.ariaName(n) != "",
			Sized:   attr(n, "width") != "" && attr(n, "height") != "" || strings.Contains(attr(n, "style"), "aspect-ratio"),
			Snippet: snippet(n),
		})
	case atom.Script:
		kind := strings.ToLower(strings.TrimSpace(attr(n, "type")))
		if kind == "application/ld+json" {
			d.StructuredData++
			return
		}
		src := p.resolve(attr(n, "src"))
		if src == "" {
			return
		}
		_, async := lookup(n, "async")
		_, deferred := lookup(n, "defer")
		d.Scripts = append(d.Scripts, Script{
			URL:      src,
			Blocking: s.inHead && !async && !deferred && kind != "module",
		})
	case atom.Iframe:
		d.Frames = append(d.Frames, Frame{
			URL:     p.resolve(attr(n, "src")),
			Titled:  s.hidden || strings.TrimSpace(attr(n, "title")) != "" || p.ariaName(n) != "",
			Snippet: snippet(n),
		})
	case atom.Button:
		if !s.hidden && p.name(n) == "" {
			d.NamelessButtons = append(d.NamelessButtons, snippet(n))
		}
	case atom.Input, atom.Select, atom.Textarea:
		p.field(n, s)
	}
}

func (p *parser) meta(n *html.Node, inHead bool) {
	d := p.doc
	content := strings.TrimSpace(attr(n, "content"))
	// A policy in the markup counts only inside <head>, and pages can have several.
	if inHead && strings.EqualFold(strings.TrimSpace(attr(n, "http-equiv")), "content-security-policy") && content != "" {
		d.Policy = strings.TrimPrefix(d.Policy+", "+content, ", ")
	}
	switch strings.ToLower(strings.TrimSpace(attr(n, "name"))) {
	case "description":
		d.Descriptions = append(d.Descriptions, collapse(content))
	case "robots":
		d.Robots = strings.TrimSpace(d.Robots + " " + strings.ToLower(content))
	case "viewport":
		d.HasViewport, d.Viewport = true, strings.ToLower(content)
	}
	if property := strings.ToLower(attr(n, "property")); strings.HasPrefix(property, "og:") && content != "" {
		if _, seen := d.OpenGraph[property]; !seen {
			d.OpenGraph[property] = content
		}
	}
}

func (p *parser) link(n *html.Node) {
	href := p.resolve(attr(n, "href"))
	if href == "" {
		return
	}
	rel := attr(n, "rel")
	switch {
	case hasToken(rel, "canonical"):
		p.doc.Canonicals = append(p.doc.Canonicals, href)
	case hasToken(rel, "stylesheet") && !hasToken(rel, "alternate"):
		p.doc.Stylesheets = append(p.doc.Stylesheets, href)
	case hasToken(rel, "icon"):
		p.doc.Icons = append(p.doc.Icons, href)
	}
}

// field records form controls that have no programmatic label. A placeholder
// is not a label: it disappears as soon as someone types.
func (p *parser) field(n *html.Node, s state) {
	kind := strings.ToLower(attr(n, "type"))
	if n.DataAtom == atom.Input {
		if kind == "password" && p.form != nil {
			p.form.HasPassword = true
		}
		switch kind {
		case "hidden", "submit", "reset":
			return // browsers name submit and reset themselves
		case "button":
			if !s.hidden && attr(n, "value") == "" && p.ariaName(n) == "" && attr(n, "title") == "" {
				p.doc.NamelessButtons = append(p.doc.NamelessButtons, snippet(n))
			}
			return
		case "image":
			if !s.hidden && attr(n, "alt") == "" && p.ariaName(n) == "" && attr(n, "title") == "" {
				p.doc.NamelessButtons = append(p.doc.NamelessButtons, snippet(n))
			}
			return
		}
	}
	if s.hidden || s.inLabel || p.labels[attr(n, "id")] || p.ariaName(n) != "" || strings.TrimSpace(attr(n, "title")) != "" {
		return
	}
	p.doc.UnlabelledInput = append(p.doc.UnlabelledInput, snippet(n))
}

// name is a practical version of the W3C accessible-name algorithm: ARIA
// first, then the content (counting image alt text), then title.
func (p *parser) name(n *html.Node) string {
	if s := p.ariaName(n); s != "" {
		return s
	}
	if s := visibleText(n); s != "" {
		return s
	}
	return collapse(attr(n, "title"))
}

func (p *parser) ariaName(n *html.Node) string {
	var parts []string
	for _, id := range strings.Fields(attr(n, "aria-labelledby")) {
		if target := p.byID[id]; target != nil {
			parts = append(parts, visibleText(target))
		}
	}
	if s := collapse(strings.Join(parts, " ")); s != "" {
		return s
	}
	return collapse(attr(n, "aria-label"))
}

// resolve makes an address absolute. It returns "" for anything that is not
// fetched over http, such as mailto:, tel:, javascript: and data:.
func (p *parser) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := p.base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

// visibleText is the text a screen reader would read inside n.
func visibleText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node, bool)
	visit = func(n *html.Node, top bool) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
			return
		case html.ElementNode:
			if !top && isHidden(n) {
				return
			}
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Template, atom.Noscript:
				return
			case atom.Img:
				b.WriteString(" " + attr(n, "alt") + " " + attr(n, "aria-label") + " ")
				return
			}
			if !top {
				if label := attr(n, "aria-label"); label != "" {
					b.WriteString(" " + label + " ")
					return
				}
			}
			if blockLevel(n.DataAtom) {
				b.WriteByte(' ')
				defer b.WriteByte(' ')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, false)
		}
	}
	visit(n, true)
	return collapse(b.String())
}

func blockLevel(a atom.Atom) bool {
	switch a {
	case atom.Div, atom.P, atom.Li, atom.Br, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Td, atom.Th, atom.Section:
		return true
	}
	return false
}

func findBody(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == atom.Body {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if body := findBody(c); body != nil {
			return body
		}
	}
	return nil
}

func rawText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

var hiddenStyle = regexp.MustCompile(`(?i)(display\s*:\s*none|visibility\s*:\s*hidden)`)

func isHidden(n *html.Node) bool {
	if _, ok := lookup(n, "hidden"); ok {
		return true
	}
	return strings.EqualFold(attr(n, "aria-hidden"), "true") || hiddenStyle.MatchString(attr(n, "style"))
}

func lookup(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func attr(n *html.Node, key string) string {
	v, _ := lookup(n, key)
	return v
}

func hasToken(list, token string) bool {
	for _, t := range strings.Fields(list) {
		if strings.EqualFold(t, token) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// snippet is the opening tag, short enough to quote in a report. Long values
// are cut, and the value of a form field is left out because a page can hold
// someone's data there.
func snippet(n *html.Node) string {
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(n.Data)
	for _, a := range n.Attr {
		switch a.Key {
		case "href", "src", "alt", "id", "name", "type", "class", "placeholder", "action", "role":
			b.WriteString(" " + a.Key + "=" + strconv.Quote(Shorten(collapse(a.Val), 60)))
		}
	}
	b.WriteByte('>')
	return Shorten(b.String(), 200)
}

// Shorten cuts s to at most n runes, marking the cut with an ellipsis.
func Shorten(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}
