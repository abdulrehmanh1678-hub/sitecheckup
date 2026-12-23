package report

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/audit"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/crawl"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/demosite"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/htmldoc"
)

func demo(t *testing.T, fixed bool) *audit.Report {
	t.Helper()
	server, err := demosite.Start(fixed)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	site, err := crawl.Run(t.Context(), crawl.Options{Start: server.URL, Transport: server.Transport})
	if err != nil {
		t.Fatal(err)
	}
	r, err := audit.Run(site, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func render(t *testing.T, r *audit.Report, b Branding) string {
	t.Helper()
	var out bytes.Buffer
	if err := HTML(&out, r, b); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func parse(t *testing.T, page string) *htmldoc.Document {
	t.Helper()
	base, _ := url.Parse("https://report.example/")
	doc, err := htmldoc.Parse(strings.NewReader(page), base)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// A report about accessibility has to be accessible itself.
func practisesWhatItPreaches(t *testing.T, page string) {
	t.Helper()
	d := parse(t, page)
	if d.Lang == "" || len(d.Titles) != 1 || !d.HasViewport || len(d.DuplicateIDs) > 0 {
		t.Errorf("lang %q, titles %v, viewport %v, duplicate ids %v", d.Lang, d.Titles, d.HasViewport, d.DuplicateIDs)
	}
	h1, last := 0, 0
	for _, h := range d.Headings {
		if h.Level == 1 {
			h1++
		}
		if last > 0 && h.Level > last+1 {
			t.Errorf("heading %q skips a level", h.Text)
		}
		last = h.Level
	}
	if h1 != 1 {
		t.Errorf("%d main headings", h1)
	}
	for _, l := range d.Links {
		if l.Name == "" {
			t.Errorf("link without text: %s", l.Snippet)
		}
		if id, ok := strings.CutPrefix(l.Href, "#"); ok && !d.Anchors[id] {
			t.Errorf("link to a missing section: %s", l.Href)
		}
	}
	for _, i := range d.Images {
		if !i.HasAlt {
			t.Errorf("image without alt: %s", i.Snippet)
		}
	}
	if len(d.Scripts)+len(d.Stylesheets) > 0 {
		t.Error("the report must be one self-contained file")
	}
}

func TestHTMLReport(t *testing.T) {
	r := demo(t, false)
	page := render(t, r, Branding{Client: "Crumb & Co.", PreparedBy: "Studio", Contact: "me@studio.example", Color: "#8a3b12"})
	practisesWhatItPreaches(t, page)
	for _, want := range []string{
		"Website audit for Crumb &amp; Co.", "Prepared by <strong>Studio</strong>", "me@studio.example", "--brand:#8a3b12",
		"Fix these first", "Images without a text description", "/img/hero.png is 2.3 MB", "&lt;img src=&#34;/img/logo.svg&#34;&gt;",
		"and 4 more pages",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the report does not say %q", want)
		}
	}
	for _, issue := range r.Issues {
		if !strings.Contains(page, `id="`+issue.ID+`"`) {
			t.Errorf("%s is missing from the report", issue.ID)
		}
	}
	if strings.Contains(page, "ZgotmplZ") {
		t.Error("the template engine blocked a value")
	}
}

func TestCleanReport(t *testing.T) {
	page := render(t, demo(t, true), Branding{})
	practisesWhatItPreaches(t, page)
	if !strings.Contains(page, "Every check passed") || strings.Contains(page, "Fix these first") || strings.Contains(page, "Prepared by") {
		t.Error("the clean report reads wrongly")
	}
}

// Everything on an audited page is written by a stranger.
func TestHostileTextIsEscaped(t *testing.T) {
	bad := `"><script>alert(1)</script>`
	r := &audit.Report{
		Site: "https://a.example/", Generated: time.Now(), Grade: "F",
		Categories: []audit.CategoryScore{{Name: audit.SEO}},
		Issues: []audit.Issue{{
			ID: "x", Title: "T", Category: audit.SEO, Severity: audit.High, AffectedPages: 1,
			Findings: []audit.Finding{{Page: "https://a.example/" + bad, Detail: bad, Snippet: bad}},
		}},
		Pages: []audit.PageSummary{{URL: "https://a.example/" + bad, Title: bad}},
		Notes: []string{bad},
	}
	page := render(t, r, Branding{Client: bad, PreparedBy: bad, Contact: bad})
	if strings.Contains(page, "<script") {
		t.Error("a script got into the report")
	}
	var out bytes.Buffer
	d := audit.Compare(r, r)
	if err := CompareHTML(&out, d, Branding{Client: bad}); err != nil || strings.Contains(out.String(), "<script") {
		t.Errorf("progress report: err %v", err)
	}
}

func TestGroup(t *testing.T) {
	var findings []audit.Finding
	for _, p := range []string{"/1", "/2", "/3", "/4", "/5", "/5"} {
		findings = append(findings, audit.Finding{Page: p, Snippet: "<img>"})
	}
	for _, d := range strings.Split("abcdefghij", "") {
		findings = append(findings, audit.Finding{Page: "/1", Detail: d})
	}
	places, hidden, just := group(findings)
	if len(places) != maxPlaces || hidden != 3 || just {
		t.Errorf("%d places, %d hidden, just pages %v", len(places), hidden, just)
	}
	if len(places[0].Pages) != 3 || places[0].More != 2 {
		t.Errorf("first place = %+v", places[0])
	}
	if _, _, just := group([]audit.Finding{{Page: "/1"}, {Page: "/2"}}); !just {
		t.Error("findings with no detail should be just pages")
	}
}

func TestCompareHTML(t *testing.T) {
	d := audit.Compare(demo(t, false), demo(t, true))
	var out bytes.Buffer
	if err := CompareHTML(&out, d, Branding{Client: "Crumb & Co."}); err != nil {
		t.Fatal(err)
	}
	practisesWhatItPreaches(t, out.String())
	if !regexp.MustCompile(`The score went from \d+ \(grade F\) to 100 \(grade A\)`).MatchString(out.String()) {
		t.Error("the progress report does not give the change")
	}
}

func TestJSONRoundTrip(t *testing.T) {
	r := demo(t, false)
	path := filepath.Join(t.TempDir(), "r.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := JSON(f, r); err != nil {
		t.Fatal(err)
	}
	f.Close()
	back, err := ReadJSON(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Score != r.Score || len(back.Issues) != len(r.Issues) || !back.Generated.Equal(r.Generated) {
		t.Error("the report changed on the way through JSON")
	}
	if render(t, back, Branding{}) != render(t, r, Branding{}) {
		t.Error("a report from JSON renders differently")
	}
}

func TestReadJSONErrors(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"text.json": "hello", "other.json": `{"schema": 99}`} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadJSON(path); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := ReadJSON(filepath.Join(dir, "none.json")); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestBranding(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 20)...)
	logo, err := LoadLogo(write("logo.png", png))
	if err != nil || !strings.HasPrefix(logo, "data:image/png;base64,") {
		t.Fatalf("LoadLogo = %q, %v", logo, err)
	}
	if page := render(t, demo(t, true), Branding{Logo: logo, PreparedBy: "Studio"}); !strings.Contains(page, `<img src="data:image/png;base64,`) || !strings.Contains(page, `alt="Studio"`) {
		t.Error("the logo is not in the report")
	}
	for name, path := range map[string]string{
		"wrong type": write("logo.txt", png), "lying name": write("fake.png", []byte("hello")),
		"too large": write("big.svg", make([]byte, maxLogoBytes+1)), "missing": filepath.Join(dir, "none.png"),
	} {
		if _, err := LoadLogo(path); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, color := range []string{"red", "#fff", "#12345g", "#123456;}body{display:none"} {
		var out bytes.Buffer
		if err := HTML(&out, &audit.Report{}, Branding{Color: color}); err == nil {
			t.Errorf("color %q was accepted", color)
		}
	}
}

func TestText(t *testing.T) {
	before, after := demo(t, false), demo(t, true)
	var out bytes.Buffer
	if err := Text(&out, before); err != nil {
		t.Fatal(err)
	}
	if err := Text(&out, after); err != nil {
		t.Fatal(err)
	}
	if err := CompareText(&out, audit.Compare(after, before)); err != nil {
		t.Fatal(err)
	}
	if err := CompareText(&out, audit.Compare(before, before)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Score 100/100, grade A", "No problems found.", "broken-link", "New (", "Still open ("} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary does not say %q", want)
		}
	}
}
