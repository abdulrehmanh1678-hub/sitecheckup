package crawl

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// testSite is a small web server that remembers what it was asked for.
type testSite struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string // "GET host/path"
	times    []time.Time
}

func newSite(t *testing.T, routes map[string]http.HandlerFunc) *testSite {
	t.Helper()
	s := &testSite{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
		s.times = append(s.times, time.Now())
		s.mu.Unlock()
		handler := routes[r.Host+r.URL.Path]
		if handler == nil {
			handler = routes[r.URL.Path]
		}
		if handler == nil {
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *testSite) count(request string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.requests {
		if r == request {
			n++
		}
	}
	return n
}

// named sends every host name to the test server, so tests can use several.
func (s *testSite) named() http.RoundTripper {
	return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, s.Listener.Addr().String())
	}}
}

func html(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}
}

func text(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, body)
	}
}

func redirect(to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusMovedPermanently) }
}

func run(t *testing.T, s *testSite, opts Options) *Site {
	t.Helper()
	if opts.Start == "" {
		opts.Start = s.URL
	}
	site, err := Run(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return site
}

func paths(s *Site) []string {
	var out []string
	for _, p := range s.Pages {
		out = append(out, strings.TrimPrefix(p.Key, strings.TrimSuffix(s.Start, "/")))
	}
	return out
}

func TestCrawlFindsPagesInOrder(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/":     html(`<a href="/b">b</a><a href="/a?utm_source=x">a</a><a href="/a#part">a</a><a href="menu.pdf">pdf</a><a href="/gone">x</a>`),
		"/a":    html(`<a href="/deep">deep</a><a href="/">home</a>`),
		"/b":    html(`<a href="/a">a</a>`),
		"/deep": html(`<p>hi`),
		"/menu.pdf": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
		},
	})
	site := run(t, s, Options{})
	if got := paths(site); !slices.Equal(got, []string{"/", "/b", "/a", "/deep"}) {
		t.Errorf("pages = %v", got)
	}
	if site.Pages[3].Depth != 2 {
		t.Errorf("depth of /deep = %d", site.Pages[3].Depth)
	}
	if r := site.Checks[s.URL+"/gone"]; r == nil || !r.Failed() {
		t.Errorf("missing page not reported: %+v", r)
	}
	if s.count("GET /a") != 1 {
		t.Error("/a was fetched more than once")
	}
	if s.count("HEAD /menu.pdf") != 1 || s.count("GET /menu.pdf") != 0 {
		t.Error("a file should be checked with HEAD only")
	}
	if site.Incomplete || site.Missing.Status != http.StatusNotFound {
		t.Errorf("Incomplete = %v, Missing = %+v", site.Incomplete, site.Missing)
	}
}

func TestOnlyReads(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<form action="/delete" method="post"><button>Go</button></form><form action="/search"><input name="q"></form>`),
	})
	run(t, s, Options{})
	for _, r := range s.requests {
		if !strings.HasPrefix(r, "GET ") && !strings.HasPrefix(r, "HEAD ") || strings.Contains(r, "/delete") || strings.Contains(r, "/search") {
			t.Errorf("unexpected request %q", r)
		}
	}
}

func TestRobotsAreObeyed(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/robots.txt": text("User-agent: *\nDisallow: /private\n"),
		"/":           html(`<a href="/private/x">x</a><a href="/hop">hop</a><a href="/private/file.pdf">f</a><img src="/private/i.png">`),
		"/hop":        redirect("/private/y"),
		"/private/x":  html("no"), "/private/y": html("no"),
	})
	site := run(t, s, Options{})
	for _, r := range s.requests {
		if strings.Contains(r, "/private") {
			t.Errorf("robots.txt ignored: %s", r)
		}
	}
	if len(site.Skipped) != 3 {
		t.Errorf("Skipped = %v", site.Skipped)
	}
	for _, r := range site.Checks {
		if r.Failed() {
			t.Errorf("%s was reported as broken", r.URL)
		}
	}
}

func TestExclude(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<a href="/blog/1">1</a><a href="/shop">s</a>`), "/blog/1": html("x"), "/shop": html("x"),
	})
	run(t, s, Options{Exclude: []string{"/blog"}})
	if s.count("GET /blog/1") != 0 || s.count("GET /shop") != 1 {
		t.Errorf("requests = %v", s.requests)
	}
}

func TestStartRefusedByRobots(t *testing.T) {
	for name, robots := range map[string]http.HandlerFunc{
		"disallowed": text("User-agent: sitecheckup\nDisallow: /"),
		"server error": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, map[string]http.HandlerFunc{"/robots.txt": robots, "/": html("x")})
			_, err := Run(t.Context(), Options{Start: s.URL})
			if !errors.Is(err, errRobots) {
				t.Errorf("err = %v", err)
			}
			if s.count("GET /") != 0 {
				t.Error("the page was fetched anyway")
			}
		})
	}
}

func TestPageBudget(t *testing.T) {
	var links strings.Builder
	routes := map[string]http.HandlerFunc{}
	for i := range 30 {
		fmt.Fprintf(&links, `<a href="/p%d">x</a>`, i)
		routes[fmt.Sprintf("/p%d", i)] = html("page")
	}
	routes["/"] = html(links.String())
	s := newSite(t, routes)
	site := run(t, s, Options{MaxPages: 5, MaxLinks: 3})
	if len(site.Pages) != 5 || !site.Incomplete {
		t.Errorf("%d pages, incomplete %v", len(site.Pages), site.Incomplete)
	}
	if n := len(s.requests); n > 15 {
		t.Errorf("%d requests for a budget of 5 pages and 3 links", n)
	}
}

func TestRateLimit(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<a href="/a">a</a><a href="/b">b</a><a href="/c">c</a>`), "/a": html("a"), "/b": html("b"), "/c": html("c"),
	})
	run(t, s, Options{Rate: 25})
	first, last := s.times[0], s.times[len(s.times)-1]
	want := time.Duration(len(s.times)-1) * 40 * time.Millisecond
	if got := last.Sub(first); got < want-30*time.Millisecond {
		t.Errorf("%d requests in %v, want at least %v", len(s.times), got, want)
	}
}

func TestCrawlDelay(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/robots.txt": text("User-agent: *\nCrawl-delay: 0.1"), "/": html("x"),
	})
	run(t, s, Options{})
	if got := s.times[len(s.times)-1].Sub(s.times[1]); got < 90*time.Millisecond {
		t.Errorf("Crawl-delay ignored: %v", got)
	}
}

func TestRedirects(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/":     html(`<a href="/old">old</a><a href="/loop">loop</a><a href="/far0">far</a><a href="/ftp">ftp</a><a href="/new">new</a>`),
		"/old":  redirect("/older"),
		"/new":  html("new"),
		"/ftp":  redirect("ftp://files.example/"),
		"/loop": redirect("/loop"), "/older": redirect("/new"),
	})
	site := run(t, s, Options{})
	old := site.Checks[s.URL+"/old"]
	if len(old.Hops) != 2 || old.Final != s.URL+"/new" || old.Failed() {
		t.Errorf("/old = %+v", old)
	}
	if len(site.Pages) != 2 {
		t.Errorf("the redirect target was counted twice: %v", paths(site))
	}
	if p := site.PageFor(s.URL + "/old"); p == nil || p.Key != s.URL+"/new" {
		t.Errorf("PageFor(/old) = %v", p)
	}
	if r := site.Checks[s.URL+"/loop"]; !errors.Is(r.Err, errRedirectLoop) || !r.Failed() {
		t.Errorf("/loop = %+v", r)
	}
	if r := site.Checks[s.URL+"/ftp"]; !r.Failed() {
		t.Errorf("/ftp = %+v", r)
	}
}

func TestTooManyRedirects(t *testing.T) {
	routes := map[string]http.HandlerFunc{"/": html(`<a href="/r0">x</a>`)}
	for i := range 20 {
		routes[fmt.Sprintf("/r%d", i)] = redirect(fmt.Sprintf("/r%d", i+1))
	}
	s := newSite(t, routes)
	site := run(t, s, Options{})
	if r := site.Checks[s.URL+"/r0"]; !errors.Is(r.Err, errTooManyHops) {
		t.Errorf("got %+v", r)
	}
}

func TestCookieWall(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie("seen"); err != nil {
				http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1", Path: "/"})
				http.Redirect(w, r, "/hello", http.StatusFound)
				return
			}
			html("welcome")(w, r)
		},
		"/hello": func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie("seen"); err != nil {
				http.Error(w, "cookies needed", http.StatusBadRequest)
				return
			}
			html("welcome")(w, r)
		},
	})
	if site := run(t, s, Options{}); len(site.Pages) != 1 {
		t.Errorf("pages = %v", paths(site))
	}
}

func TestStartMovesToWWW(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"shop.example/":               redirect("http://www.shop.example/"),
		"www.shop.example/":           html(`<a href="http://shop.example/a">a</a><a href="http://other.example/x">o</a>`),
		"shop.example/a":              redirect("http://www.shop.example/a"),
		"www.shop.example/a":          html("a"),
		"other.example/x":             html(`<a href="/y">never followed</a>`),
		"other.example/y":             html("no"),
		"www.shop.example/robots.txt": text(""),
	})
	site := run(t, s, Options{Start: "http://shop.example", Transport: s.named()})
	if site.Start != "http://www.shop.example/" || len(site.Pages) != 2 {
		t.Errorf("start %s, pages %v", site.Start, paths(site))
	}
	if r := site.Checks["http://other.example/x"]; r == nil || r.Failed() {
		t.Errorf("external link = %+v", r)
	}
	if s.count("GET /y") != 0 || s.count("HEAD /y") != 0 || s.count("HEAD /x") != 1 {
		t.Error("another website was crawled")
	}

	site = run(t, s, Options{Start: "http://shop.example", Transport: s.named(), SkipExternal: true})
	if site.Checks["http://other.example/x"] != nil {
		t.Error("SkipExternal did not skip")
	}
}

func TestServersThatDislikeHEAD(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<a href="/f.pdf">f</a><a href="/login.pdf">l</a><img src="/i.png"><img src="/i.png">`),
		"/f.pdf": func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
			}
		},
		"/login.pdf": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
		"/i.png": func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush() // no Content-Length
			_, _ = w.Write(make([]byte, 5000))
		},
	})
	site := run(t, s, Options{})
	if site.Checks[s.URL+"/f.pdf"].Failed() {
		t.Error("a file that works with GET was called broken")
	}
	if r := site.Checks[s.URL+"/login.pdf"]; r.Failed() || !r.Unsure() {
		t.Error("403 should be unsure, not broken")
	}
	if r := site.Resources[s.URL+"/i.png"]; r.Wire != 5000 {
		t.Errorf("image size = %d", r.Wire)
	}
}

func TestCompressedSizes(t *testing.T) {
	css := strings.Repeat("a{color:red}\n", 1000)
	s := newSite(t, map[string]http.HandlerFunc{
		"/": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			fmt.Fprint(zw, `<title>Zipped</title><link rel="stylesheet" href="/s.css">`+strings.Repeat("<p>hello</p>", 500))
			zw.Close()
		},
		"/s.css": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			fmt.Fprint(zw, css)
			zw.Close()
		},
	})
	site := run(t, s, Options{})
	page := site.Pages[0]
	if page.Doc.Titles[0] != "Zipped" || page.Wire <= 0 || page.Wire > 1000 {
		t.Errorf("title %v, wire %d", page.Doc.Titles, page.Wire)
	}
	if r := site.Resources[s.URL+"/s.css"]; r.Wire <= 0 || r.Wire > int64(len(css))/10 {
		t.Errorf("stylesheet wire size = %d", r.Wire)
	}
}

func TestOldEncodings(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
			_, _ = w.Write([]byte("<title>Caf\xe9</title>"))
		},
	})
	if got := run(t, s, Options{}).Pages[0].Doc.Titles[0]; got != "Café" {
		t.Errorf("title = %q", got)
	}
}

func TestBusyServerGetsAPause(t *testing.T) {
	var calls int
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<a href="/busy">b</a>`),
		"/busy": func(w http.ResponseWriter, r *http.Request) {
			if calls++; calls == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			html("fine now")(w, r)
		},
	})
	started := time.Now()
	site := run(t, s, Options{})
	if len(site.Pages) != 2 {
		t.Errorf("pages = %v", paths(site))
	}
	if time.Since(started) < time.Second {
		t.Error("Retry-After was ignored")
	}
}

func TestSitemaps(t *testing.T) {
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	fmt.Fprint(zw, `<urlset><url><loc>http://shop.example/hidden</loc></url></urlset>`)
	zw.Close()
	s := newSite(t, map[string]http.HandlerFunc{
		"/robots.txt": text("Sitemap: http://shop.example/index.xml\nSitemap: http://evil.example/map.xml"),
		"/index.xml":  text(`<?xml version="1.0"?><sitemapindex><sitemap><loc>http://shop.example/a.xml</loc></sitemap><sitemap><loc>http://shop.example/b.xml.gz</loc></sitemap><sitemap><loc>http://shop.example/bad.xml</loc></sitemap></sitemapindex>`),
		"/a.xml":      text(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc> http://shop.example/ </loc></url><url><loc>http://elsewhere.example/</loc></url></urlset>`),
		"/b.xml.gz":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipped.Bytes()) },
		"/bad.xml":    text("<html>not a sitemap"),
		"/map.xml":    text("<urlset></urlset>"),
		"/":           html("home"), "/hidden": html("hidden"),
	})
	site := run(t, s, Options{Start: "http://shop.example", Transport: s.named()})
	if !slices.Equal(site.Sitemap.URLs, []string{"http://shop.example/", "http://shop.example/hidden"}) || len(site.Sitemap.Files) != 3 {
		t.Errorf("sitemap = %+v", site.Sitemap)
	}
	if len(site.Pages) != 2 || site.Pages[1].Depth != -1 {
		t.Errorf("sitemap-only page not crawled: %v", paths(site))
	}
	if s.count("GET /map.xml") != 0 {
		t.Error("fetched a sitemap from another site")
	}
}

func TestNofollowIsCheckedButNotCrawled(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/": html(`<a rel="nofollow" href="/login">l</a>`), "/login": html(`<a href="/inner">i</a>`),
	})
	site := run(t, s, Options{})
	if len(site.Pages) != 1 || s.count("HEAD /login") != 1 || s.count("GET /inner") != 0 {
		t.Errorf("requests = %v", s.requests)
	}
}

func TestStartErrors(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{"/file": text("plain")})
	closed := httptest.NewServer(nil)
	closed.Close()
	for start, want := range map[string]string{
		s.URL + "/nothing":        "404 Not Found",
		s.URL + "/file":           "not a web page",
		closed.URL:                "could not connect",
		"":                        "no address",
		"mailto://x":              "only http and https",
		"https://":                "no domain name",
		"https://me:pw@a.example": "leave the user name and password out",
		"http://[::1":             "not a web address",
	} {
		_, err := Run(t.Context(), Options{Start: start})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Run(%q) = %v, want %q", start, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "pw") {
			t.Error("the error repeats a password")
		}
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	s := newSite(t, map[string]http.HandlerFunc{
		"/": func(http.ResponseWriter, *http.Request) { <-release },
	})
	defer close(release)
	_, err := Run(t.Context(), Options{Start: s.URL, Timeout: 50 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(ctx, Options{Start: s.URL}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
}

func TestCertificateErrorsAreExplained(t *testing.T) {
	s := httptest.NewUnstartedServer(html("x"))
	s.Config.ErrorLog = nil
	s.StartTLS()
	defer s.Close()
	_, err := Run(t.Context(), Options{Start: s.URL})
	if err == nil || !strings.Contains(err.Error(), "certificate is not trusted") {
		t.Errorf("err = %v", err)
	}
}

func TestParseStart(t *testing.T) {
	for in, want := range map[string]string{
		"shop.example":            "https://shop.example/",
		" http://shop.example/x ": "http://shop.example/x",
		"shop.example/a#b":        "https://shop.example/a",
		"localhost:8080":          "https://localhost:8080/",
	} {
		u, err := ParseStart(in)
		if err != nil || u.String() != want {
			t.Errorf("ParseStart(%q) = %v, %v, want %s", in, u, err, want)
		}
	}
}

func TestKey(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPS://Shop.Example:443":             "https://shop.example/",
		"http://a.example:80/x#y":              "http://a.example/x",
		"http://a.example:8080/x?":             "http://a.example:8080/x",
		"http://a.example/?utm_source=q&p=2&":  "http://a.example/?p=2",
		"http://a.example/?b=1&a=2&fbclid=abc": "http://a.example/?b=1&a=2",
		"http://a.example/A":                   "http://a.example/A",
	} {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}
