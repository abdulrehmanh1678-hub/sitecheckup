package audit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/crawl"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/demosite"
)

func auditDemo(t *testing.T, fixed bool, ignore ...string) *Report {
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
	report, err := Run(site, "test", ignore)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func ids(r *Report) map[string]Issue {
	out := map[string]Issue{}
	for _, issue := range r.Issues {
		out[issue.ID] = issue
	}
	return out
}

// The broken bakery has a known set of mistakes. Each must be found on
// exactly the pages that have it.
func TestBrokenDemo(t *testing.T) {
	r := auditDemo(t, false)
	want := map[string]string{ // rule: pages affected, or "site"
		"title-length": "/ /contact", "title-duplicate": "/breads /cakes /about",
		"description-missing": "/ /breads /about /contact /wholesale", "description-length": "/cakes",
		"h1-multiple": "/about", "noindex": "/order", "canonical-missing": "/ /breads /cakes /about /contact /wholesale",
		"sitemap-stale": "site", "orphan-page": "/wholesale", "social-preview": "/ /breads /cakes /about /contact /wholesale",
		"thin-content": "/wholesale",
		"broken-link":  "/ /about", "broken-external-link": "/about", "broken-file": "/about", "broken-anchor": "/",
		"redirect-chain": "/about",
		"image-alt":      "all", "form-label": "/contact", "button-name": "/contact", "link-name": "all", "html-lang": "all",
		"viewport": "/wholesale", "zoom-blocked": "/order", "heading-order": "/cakes", "vague-link": "/",
		"alt-filename": "/breads", "frame-title": "/contact", "duplicate-id": "/cakes",
		"slow-response": "/cakes", "page-weight": "/", "large-image": "/", "compression": "all", "caching": "all",
		"blocking-script": "all", "image-size": "all",
		"http-redirect": "site", "mixed-content": "/order", "insecure-form": "/contact", "cookie-flags": "site",
		"hsts": "all", "csp": "all", "nosniff": "all", "framing": "all", "version-leak": "site",
	}
	got := map[string]string{}
	for _, issue := range r.Issues {
		if issue.SiteWide {
			got[issue.ID] = "site"
			continue
		}
		var pages []string
		for _, f := range issue.Findings {
			if p := Short(r.Site, f.Page); !slices.Contains(pages, p) {
				pages = append(pages, p)
			}
		}
		got[issue.ID] = strings.Join(pages, " ")
		if len(pages) == r.Stats.Pages {
			got[issue.ID] = "all"
		}
	}
	for id, pages := range want {
		if !sameWords(got[id], pages) {
			t.Errorf("%s: found on %q, want %q", id, got[id], pages)
		}
	}
	for id, pages := range got {
		if _, ok := want[id]; !ok {
			t.Errorf("%s: unexpected finding on %q", id, pages)
		}
	}
	if len(r.Issues)+len(r.Passed) != len(Rules) {
		t.Errorf("%d issues and %d passed do not add up to %d rules", len(r.Issues), len(r.Passed), len(Rules))
	}
	if r.ScoreAfterTop <= r.Score {
		t.Errorf("fixing the top issues should help: %d then %d", r.Score, r.ScoreAfterTop)
	}
}

func sameWords(a, b string) bool {
	x, y := strings.Fields(a), strings.Fields(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// A well-made site must come out clean: false alarms cost a freelancer trust.
func TestFixedDemoHasNoIssues(t *testing.T) {
	r := auditDemo(t, true)
	for _, issue := range r.Issues {
		t.Errorf("false alarm %s: %+v", issue.ID, issue.Findings)
	}
	if r.Score != 100 || r.Grade != "A" || len(r.Notes) != 0 {
		t.Errorf("score %d, grade %s, notes %v", r.Score, r.Grade, r.Notes)
	}
}

func TestIgnore(t *testing.T) {
	r := auditDemo(t, true, "csp", "hsts")
	for _, p := range r.Passed {
		if p.ID == "csp" || p.ID == "hsts" {
			t.Errorf("%s ran although it was switched off", p.ID)
		}
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "2 checks were switched off") {
		t.Errorf("notes = %v", r.Notes)
	}
	if _, err := Run(&crawl.Site{}, "test", []string{"typo"}); err == nil {
		t.Error("an unknown rule name should be an error")
	}
}

// When every page is an empty frame, checks on its content have nothing to look at. They must not count as passed.
func TestEmptyFramesPassNothing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html lang="en"><div id="root"></div><script src="/app.js"></script>`)
	}))
	defer server.Close()
	site, err := crawl.Run(t.Context(), crawl.Options{Start: server.URL, SkipExternal: true})
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(site, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	passed := map[string]bool{}
	for _, p := range report.Passed {
		passed[p.ID] = true
	}
	for _, id := range []string{"image-alt", "form-label", "button-name", "link-name", "heading-order", "h1-multiple"} {
		if passed[id] {
			t.Errorf("%s passed on a page with nothing in it", id)
		}
	}
	if !passed["html-lang"] {
		t.Error("html-lang can be judged from the frame, so it should have passed")
	}
}

// Cases the demo does not cover, each on a tiny site of its own.
func TestRulesOnSmallSites(t *testing.T) {
	page := func(body string, headers ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			for i := 0; i+1 < len(headers); i += 2 {
				w.Header().Add(headers[i], headers[i+1])
			}
			fmt.Fprint(w, body)
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	tests := []struct {
		name   string
		routes map[string]http.HandlerFunc
		find   string // rules that must be broken
		clear  string // rules that must not be
		detail string // text one of the findings must hold
	}{
		{
			name:   "an empty page",
			routes: map[string]http.HandlerFunc{"/": page("<p>Hello")},
			find:   "title-missing h1-missing viewport sitemap-missing robots-missing https",
			clear:  "title-length hsts http-redirect certificate mixed-content sitemap-stale orphan-page",
		},
		{
			name:   "every address answers OK",
			routes: map[string]http.HandlerFunc{"/": page("x"), "/sitecheckup-page-that-should-not-exist": page("Sorry")},
			find:   "soft-404",
		},
		{
			name: "one redirect is a small problem",
			routes: map[string]http.HandlerFunc{
				"/":    page(`<a href="/old">Old</a>`),
				"/old": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/new", http.StatusMovedPermanently) },
				"/new": page("x"),
			},
			find: "redirected-link", clear: "redirect-chain broken-link", detail: `"Old" goes to /old, now /new`,
		},
		{
			name: "canonical links",
			routes: map[string]http.HandlerFunc{
				"/":  page(`<link rel="canonical" href="https://elsewhere.example/"><a href="/b">b</a><a href="/gone">g</a>`),
				"/b": page(`<link rel="canonical" href="/gone">`),
			},
			find: "canonical-wrong", clear: "canonical-missing", detail: "The canonical link goes to /gone, which answers 404 Not Found",
		},
		{
			name: "a copy that names its original is not a duplicate",
			routes: map[string]http.HandlerFunc{
				"/":      page(`<title>Our lovely shop</title><a href="/print">p</a>`),
				"/print": page(`<title>Our lovely shop</title><link rel="canonical" href="/">`),
			},
			clear: "title-duplicate",
		},
		{
			name:   "noindex in a header",
			routes: map[string]http.HandlerFunc{"/": page("x", "X-Robots-Tag", "noindex, nofollow")},
			find:   "noindex", clear: "description-missing thin-content social-preview canonical-missing",
		},
		{
			name:   "sign-in walls and bot walls are not broken links",
			routes: map[string]http.HandlerFunc{"/": page(`<a href="/a">a</a><a href="/b">b</a>`), "/a": status(401), "/b": status(429)},
			clear:  "broken-link",
		},
		{
			name:   "server errors are broken links",
			routes: map[string]http.HandlerFunc{"/": page(`<a href="/a">Shop</a>`), "/a": status(500)},
			find:   "broken-link", detail: `"Shop" goes to /a, which answers 500 Internal Server Error`,
		},
		{
			name: "script routes and jump-to-top are not broken anchors",
			routes: map[string]http.HandlerFunc{
				"/": page(`<a href="#">a</a><a href="#top">b</a><a href="#/cart">c</a><a href="#!page">d</a><a href="#ok">e</a><p id="ok">`),
			},
			clear: "broken-anchor",
		},
		{
			name:   "password sent over plain http",
			routes: map[string]http.HandlerFunc{"/": page(`<form><input type="password" aria-label="Password"></form>`)},
			find:   "insecure-form", detail: "A password is sent to http://",
		},
		{
			name:   "cookies are named and their values kept out",
			routes: map[string]http.HandlerFunc{"/": page("x", "Set-Cookie", "theme=s3cret-a; Secure", "Set-Cookie", "session_id=s3cret-b; Secure")},
			find:   "cookie-flags", detail: `Cookie "session_id" lacks HttpOnly`,
		},
		{
			name:   "decorative images",
			routes: map[string]http.HandlerFunc{"/": page(`<img src="data:," alt=""><img src="data:," role="presentation"><img src="data:," aria-hidden="true">`)},
			clear:  "image-alt broken-file",
		},
		{
			name:   "framing allowed or refused by either header",
			routes: map[string]http.HandlerFunc{"/": page("x", "X-Frame-Options", "DENY", "Server", "nginx")},
			clear:  "framing version-leak", find: "csp",
		},
		{
			name: "a policy in the page itself counts, but can't stop framing",
			routes: map[string]http.HandlerFunc{
				"/": page(`<head><meta http-equiv="Content-Security-Policy" content="default-src 'self'; frame-ancestors 'none'"></head>`),
			},
			clear: "csp", find: "framing",
		},
		{
			name:   "an app's empty frame is one finding, not a missing heading and thin text",
			routes: map[string]http.HandlerFunc{"/": page(`<div id="root"></div><script type="module" src="data:,"></script><script src="/app.js"></script>`), "/app.js": page("")},
			find:   "script-built", clear: "h1-missing thin-content", detail: "1 page builds itself in the browser",
		},
		{
			name: "a frame that says it needs JavaScript",
			routes: map[string]http.HandlerFunc{
				"/":       page(`<header>Invoices Clients Settings</header><button></button><main></main><noscript><p>This app needs JavaScript.</p></noscript><script src="/app.js"></script>`),
				"/app.js": page(""),
			},
			find: "script-built button-name", clear: "h1-missing thin-content", detail: "3 words before scripts run",
		},
		{
			name: "a short page with a heading and a script is an ordinary page",
			routes: map[string]http.HandlerFunc{
				"/":       page(`<h1>Closed</h1><div id="map"></div><noscript>Turn on JavaScript to see the map</noscript><script src="/map.js"></script>`),
				"/map.js": page(""),
			},
			find: "thin-content", clear: "script-built",
		},
		{
			name: "a link into a script-built page can't be judged",
			routes: map[string]http.HandlerFunc{
				"/":       page(`<h1>Shop</h1><a href="/app#basket">Basket</a>`),
				"/app":    page(`<div id="app"></div><script src="/app.js"></script>`),
				"/app.js": page(""),
			},
			find: "script-built", clear: "broken-anchor",
		},
		{
			name:   "a policy in the page's body is ignored by browsers",
			routes: map[string]http.HandlerFunc{"/": page(`<p>Hello<meta http-equiv="Content-Security-Policy" content="default-src 'self'">`)},
			find:   "csp",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if h := tt.routes[r.URL.Path]; h != nil {
					h(w, r)
					return
				}
				http.NotFound(w, r)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			site, err := crawl.Run(t.Context(), crawl.Options{Start: server.URL, SkipExternal: true})
			if err != nil {
				t.Fatal(err)
			}
			report, err := Run(site, "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			broken := ids(report)
			for _, id := range strings.Fields(tt.find) {
				if Lookup(id) == nil {
					t.Fatalf("no rule %q", id)
				}
				if _, ok := broken[id]; !ok {
					t.Errorf("%s was not found", id)
				}
			}
			for _, id := range strings.Fields(tt.clear) {
				if Lookup(id) == nil {
					t.Fatalf("no rule %q", id)
				}
				if issue, ok := broken[id]; ok {
					t.Errorf("%s is a false alarm: %+v", id, issue.Findings)
				}
			}
			all := fmt.Sprintf("%+v", report)
			if tt.detail != "" && !strings.Contains(all, tt.detail) {
				t.Errorf("no finding says %q", tt.detail)
			}
			if strings.Contains(all, "s3cret") {
				t.Error("a cookie value leaked into the report")
			}
		})
	}
}

func TestCertificateAboutToExpire(t *testing.T) {
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	rule := Lookup("certificate")
	for days, want := range map[int]int{5: 1, 60: 0} {
		site := &crawl.Site{Start: "https://a.example/", Started: now, Pages: []*crawl.Page{{
			Response: &crawl.Response{CertExpires: now.Add(time.Duration(days) * 24 * time.Hour)},
		}}}
		var found []string
		rule.check(site, func(_ *crawl.Page, detail, _ string) { found = append(found, detail) })
		if len(found) != want {
			t.Errorf("%d days left: %v", days, found)
		}
		if want == 1 && found[0] != "It runs out on 6 May 2026, 5 days from the day of this audit" {
			t.Errorf("detail = %q", found[0])
		}
	}
}

func TestScoring(t *testing.T) {
	r := &Report{
		Passed: []Passed{{ID: "a", Category: SEO}, {ID: "b", Category: Links}},
		Issues: []Issue{
			{ID: "low", Category: SEO, Severity: Low, points: 4},
			{ID: "high", Category: SEO, Severity: High, points: 25},
			{ID: "medium", Category: Links, Severity: Medium, points: 10},
		},
	}
	score(r)
	// Search 71 at weight 25, links 90 at weight 20; the rest did not run.
	if r.Score != 79 || r.Grade != "C" || r.ScoreAfterTop != 100 {
		t.Errorf("score %d, grade %s, after %d", r.Score, r.Grade, r.ScoreAfterTop)
	}
	var order []string
	for _, issue := range r.Issues {
		order = append(order, issue.ID)
	}
	if !slices.Equal(order, []string{"high", "medium", "low"}) {
		t.Errorf("order = %v", order)
	}
	if r.Issues[0].Gain != 13.9 {
		t.Errorf("gain = %v", r.Issues[0].Gain)
	}
	if len(r.Categories) != 2 {
		t.Errorf("categories that did not run should be left out: %v", r.Categories)
	}
}

func TestScoreLimits(t *testing.T) {
	r := &Report{}
	for range 10 {
		r.Issues = append(r.Issues, Issue{Category: SEO, Severity: High, points: 25})
	}
	score(r)
	if r.Score != 0 || r.Grade != "F" {
		t.Errorf("score %d, grade %s", r.Score, r.Grade)
	}
	if round(99.9) != 99 || round(100) != 100 {
		t.Error("100 must mean that nothing is wrong")
	}
	for score, want := range map[int]string{90: "A", 89: "B", 80: "B", 79: "C", 69: "D", 59: "F"} {
		if Grade(score) != want {
			t.Errorf("Grade(%d) = %s", score, Grade(score))
		}
	}
}

func TestRulesAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Rules {
		if seen[r.ID] {
			t.Errorf("%s appears twice", r.ID)
		}
		seen[r.ID] = true
		if r.Title == "" || r.Good == "" || r.Why == "" || r.Fix == "" || r.check == nil {
			t.Errorf("%s is missing a text or its check", r.ID)
		}
	}
	var weights float64
	for _, c := range Categories {
		weights += c.Weight
	}
	if weights < 0.999 || weights > 1.001 {
		t.Errorf("category weights add up to %v", weights)
	}
}

func TestCompare(t *testing.T) {
	before := &Report{
		Site: "https://a.example/", Score: 40, Grade: "F",
		Categories: []CategoryScore{{Name: SEO, Score: 40}},
		Issues: []Issue{
			{ID: "fixed"}, {ID: "still", Findings: make([]Finding, 5)}, {ID: "not-run-again"},
		},
	}
	after := &Report{
		Site: "https://a.example/", Score: 70, Grade: "C",
		Categories: []CategoryScore{{Name: SEO, Score: 70}, {Name: Speed, Score: 100}},
		Passed:     []Passed{{ID: "fixed"}, {ID: "always-fine"}},
		Issues:     []Issue{{ID: "still", Findings: make([]Finding, 2)}, {ID: "new"}},
	}
	d := Compare(before, after)
	if len(d.Fixed) != 1 || d.Fixed[0].ID != "fixed" {
		t.Errorf("Fixed = %+v (a check that did not run again is not a fix)", d.Fixed)
	}
	if len(d.New) != 1 || d.New[0].ID != "new" {
		t.Errorf("New = %+v", d.New)
	}
	if len(d.Remaining) != 1 || d.Remaining[0].Before != 5 || d.Remaining[0].Now != 2 {
		t.Errorf("Remaining = %+v", d.Remaining)
	}
	if len(d.Categories) != 1 || d.Categories[0] != (CategoryDiff{SEO, 40, 70}) {
		t.Errorf("Categories = %+v", d.Categories)
	}
}

func TestHelpers(t *testing.T) {
	for viewport, want := range map[string]bool{
		"width=device-width, initial-scale=1": false, "user-scalable=no": true, "user-scalable = 0": true,
		"maximum-scale=1.0": true, "maximum-scale=5": false, "maximum-scale=1; width=device-width": true, "": false,
	} {
		if blocksZoom(viewport) != want {
			t.Errorf("blocksZoom(%q) != %v", viewport, want)
		}
	}
	for control, want := range map[string]bool{
		"max-age=60": true, "public, max-age=0": false, "no-cache": false, "no-store, max-age=9": false, "": false, "max-age=soon": false,
	} {
		if cacheable(http.Header{"Cache-Control": {control}}) != want {
			t.Errorf("cacheable(%q) != %v", control, want)
		}
	}
	if !cacheable(http.Header{"Expires": {time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)}}) {
		t.Error("Expires in the future should count")
	}
	for n, want := range map[int64]string{999: "999 B", 1500: "2 KB", 2_345_678: "2.3 MB"} {
		if Bytes(n) != want {
			t.Errorf("Bytes(%d) = %s", n, Bytes(n))
		}
	}
	for address, want := range map[string]string{
		"https://a.example/x?y=1": "/x?y=1", "https://a.example": "/", "http://a.example/x": "http://a.example/x", "https://b.example/": "https://b.example/",
	} {
		if got := Short("https://a.example/", address); got != want {
			t.Errorf("Short(%q) = %q", address, got)
		}
	}
}
