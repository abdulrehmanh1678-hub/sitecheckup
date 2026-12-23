// Package crawl visits a website politely and records what it finds. It obeys
// robots.txt, spaces out its requests, stops at a page budget and only ever
// sends GET and HEAD requests.
package crawl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html/charset"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/htmldoc"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/robots"
)

// Agent is the name to use in robots.txt to give this tool its own rules.
const Agent = "sitecheckup"

// Options control a crawl. The zero value of each field picks a default,
// except Rate, where zero means no limit and is meant for local test servers.
type Options struct {
	Start        string
	MaxPages     int
	MaxResources int // images, scripts and stylesheets to measure
	MaxLinks     int // links to check that were not crawled as pages
	SkipExternal bool
	Exclude      []string // path prefixes to leave alone
	Rate         float64  // requests per second to any one host
	Workers      int
	Timeout      time.Duration
	UserAgent    string
	Transport    http.RoundTripper
	// Progress is called as work is done. Calls never overlap.
	Progress func(stage string, done int, address string)
}

// Page is an HTML page that answered with a success status.
type Page struct {
	*Response
	Key   string
	Depth int // clicks from the start page, or -1 when only the sitemap led here
	Doc   *htmldoc.Document
}

// Site is the result of a crawl.
type Site struct {
	Start      string // the address the crawl settled on after redirects
	Requested  string
	Pages      []*Page
	Checks     map[string]*Response // every address asked for, by Key
	Resources  map[string]*Response // images, scripts and stylesheets, by Key
	Robots     *Response
	Sitemap    Sitemap
	PlainHTTP  *Response // http:// version of an https site, nil if not asked
	Missing    *Response // answer for a page that cannot exist
	Skipped    []string  // addresses robots.txt or --exclude ruled out
	Incomplete bool      // the page budget ran out first
	Started    time.Time
	Elapsed    time.Duration
}

// PageFor returns the crawled page that address leads to, or nil.
func (s *Site) PageFor(address string) *Page {
	key := Key(address)
	if r := s.Checks[key]; r != nil && r.Final != "" {
		key = Key(r.Final)
	}
	for _, p := range s.Pages {
		if p.Key == key {
			return p
		}
	}
	return nil
}

// missingPath should not exist on any site. A site that answers it with
// "200 OK" hides its broken links from every checker, search engines included.
const missingPath = "/sitecheckup-page-that-should-not-exist"

type crawler struct {
	opts  Options
	fetch *fetcher
	site  *url.URL

	robotsMu sync.Mutex
	policies map[string]*robots.Policy
	robotsAt map[string]*Response

	mu      sync.Mutex
	result  *Site
	skipped map[string]bool
	done    int
}

// Run crawls a site.
func Run(ctx context.Context, opts Options) (*Site, error) {
	opts = withDefaults(opts)
	start, err := ParseStart(opts.Start)
	if err != nil {
		return nil, err
	}
	c := &crawler{
		opts:     opts,
		fetch:    newFetcher(opts),
		site:     start,
		policies: map[string]*robots.Policy{},
		robotsAt: map[string]*Response{},
		skipped:  map[string]bool{},
		result: &Site{
			Requested: start.String(),
			Checks:    map[string]*Response{},
			Resources: map[string]*Response{},
			Started:   time.Now(),
		},
	}

	first := c.getPage(ctx, start.String())
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case errors.Is(first.Err, errRobots):
		return nil, fmt.Errorf("%s: %w. If this is your site, allow the user agent %q there", first.Final, errRobots, Agent)
	case first.Err != nil:
		return nil, fmt.Errorf("could not open %s: %s", first.Final, Explain(first.Err))
	case first.Status >= 400:
		return nil, fmt.Errorf("could not open %s: the server answered %d %s", first.Final, first.Status, http.StatusText(first.Status))
	case !isHTML(first.Header):
		return nil, fmt.Errorf("%s is not a web page (it is %s)", first.Final, contentType(first.Header))
	}
	if c.site, err = url.Parse(first.Final); err != nil {
		return nil, err
	}
	c.result.Start = first.Final

	policy := c.policy(ctx, c.site)
	c.result.Robots = c.robotsAt[origin(c.site)]
	c.result.Sitemap = c.loadSitemap(ctx, policy.Sitemaps)

	c.crawlPages(ctx, first)
	c.measureResources(ctx)
	c.checkLinks(ctx)
	c.siteProbes(ctx)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.result.Elapsed = time.Since(c.result.Started)
	return c.result, nil
}

func withDefaults(o Options) Options {
	set := func(v *int, def int) {
		if *v == 0 {
			*v = def
		}
	}
	set(&o.MaxPages, 50)
	set(&o.MaxResources, 200)
	set(&o.MaxLinks, 200)
	set(&o.Workers, 4)
	if o.Timeout == 0 {
		o.Timeout = 15 * time.Second
	}
	if o.UserAgent == "" {
		o.UserAgent = "Mozilla/5.0 (compatible; " + Agent + "; +https://github.com/abdulrehmanh1678-hub/sitecheckup)"
	}
	return o
}

// ParseStart accepts what people type, so "shop.example" means
// "https://shop.example/".
func ParseStart(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("no address given")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%q is not a web address", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("only http and https addresses can be audited, not %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%q has no domain name", raw)
	}
	if u.User != nil {
		return nil, errors.New("leave the user name and password out of the address: it is printed in the report")
	}
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// policy loads and remembers robots.txt for the origin of u.
func (c *crawler) policy(ctx context.Context, u *url.URL) *robots.Policy {
	c.robotsMu.Lock()
	defer c.robotsMu.Unlock()
	at := origin(u)
	if p, ok := c.policies[at]; ok {
		return p
	}
	resp := c.fetch.do(ctx, request{method: http.MethodGet, url: at + "/robots.txt", keep: always})
	var p *robots.Policy
	switch {
	case resp.Err != nil || resp.Status >= 500 || resp.Status == http.StatusTooManyRequests:
		p = robots.DisallowAll()
	case resp.Status >= 400:
		p = robots.AllowAll()
	default:
		p = robots.Parse(resp.Body, Agent)
	}
	// If the server cannot be reached at all, let the page request fail with
	// the real reason instead of blaming robots.txt.
	if resp.Err != nil && resp.Status == 0 {
		p = robots.AllowAll()
	}
	c.fetch.slowDown(u.Host, p.CrawlDelay)
	c.policies[at], c.robotsAt[at] = p, resp
	return p
}

// allowed is the check made before every request to the site being audited.
func (c *crawler) allowed(ctx context.Context, u *url.URL) bool {
	if sameSite(u.Host, c.site.Host) {
		for _, prefix := range c.opts.Exclude {
			if strings.HasPrefix(u.Path, prefix) {
				return false
			}
		}
	}
	return c.policy(ctx, u).Allowed(u)
}

func (c *crawler) getPage(ctx context.Context, address string) *Response {
	return c.fetch.do(ctx, request{method: http.MethodGet, url: address, allow: c.allowed, keep: isHTML})
}

type target struct {
	address string
	depth   int
}

// crawlPages walks the site breadth first, so the pages closest to the start
// page are the ones kept when the budget is small.
func (c *crawler) crawlPages(ctx context.Context, first *Response) {
	queued := map[string]bool{Key(first.URL): true, Key(first.Final): true}
	var queue []target
	add := func(address string, depth int) {
		u, err := url.Parse(address)
		if err != nil || !sameSite(u.Host, c.site.Host) || !looksLikePage(u) {
			return
		}
		if key := keyOf(u); !queued[key] {
			queued[key] = true
			queue = append(queue, target{key, depth})
		}
	}
	accept := func(resp *Response, depth int) {
		c.result.Checks[Key(resp.URL)] = resp
		page := c.asPage(resp, depth)
		if page == nil {
			return
		}
		queued[page.Key] = true
		c.result.Pages = append(c.result.Pages, page)
		if strings.Contains(page.Doc.Robots, "nofollow") {
			return
		}
		for _, link := range page.Doc.Links {
			if link.URL != "" && !link.NoFollow {
				next := depth + 1
				if depth < 0 {
					next = -1
				}
				add(link.URL, next)
			}
		}
	}

	accept(first, 0)
	fromSitemap := false
	for ctx.Err() == nil {
		if len(queue) == 0 && !fromSitemap {
			fromSitemap = true
			for _, address := range c.result.Sitemap.URLs {
				add(address, -1)
			}
		}
		room := c.opts.MaxPages - len(c.result.Pages)
		if len(queue) == 0 {
			return
		}
		if room <= 0 {
			c.result.Incomplete = true
			return
		}
		batch := queue[:min(len(queue), room, 2*c.opts.Workers)]
		queue = queue[len(batch):]

		responses := make([]*Response, len(batch))
		c.each(len(batch), func(i int) {
			responses[i] = c.getPage(ctx, batch[i].address)
			c.progress("Reading pages", batch[i].address)
		})
		for i, resp := range responses {
			accept(resp, batch[i].depth)
		}
	}
}

// asPage returns nil for anything that is not a new HTML page of this site.
func (c *crawler) asPage(resp *Response, depth int) *Page {
	if errors.Is(resp.Err, errRobots) {
		c.skip(resp.Final)
	}
	if resp.Err != nil || resp.Status >= 300 || !isHTML(resp.Header) {
		return nil
	}
	final, err := url.Parse(resp.Final)
	if err != nil || origin(final) != origin(c.site) {
		return nil
	}
	key := keyOf(final)
	for _, p := range c.result.Pages {
		if p.Key == key {
			return nil // another address for a page already read
		}
	}
	reader, err := charset.NewReader(bytes.NewReader(resp.Body), resp.Header.Get("Content-Type"))
	if err != nil {
		return nil
	}
	doc, err := htmldoc.Parse(reader, final)
	if err != nil {
		return nil
	}
	resp.Body = nil // the document is all the audit needs
	return &Page{Response: resp, Key: key, Depth: depth, Doc: doc}
}

func (c *crawler) measureResources(ctx context.Context) {
	var list []string
	image := map[string]bool{}
	seen := map[string]bool{}
	add := func(address string, isImage bool) {
		key := Key(address)
		if address == "" || seen[key] || len(list) >= c.opts.MaxResources {
			return
		}
		seen[key], image[key] = true, isImage
		list = append(list, key)
	}
	for _, page := range c.result.Pages {
		for _, address := range page.Doc.Stylesheets {
			add(address, false)
		}
		for _, script := range page.Doc.Scripts {
			add(script.URL, false)
		}
		for _, img := range page.Doc.Images {
			add(img.URL, true)
		}
	}
	c.done = 0
	c.each(len(list), func(i int) {
		var resp *Response
		if image[list[i]] {
			resp = c.head(ctx, list[i], true)
		} else {
			// Text files are fetched whole: servers often leave the size and
			// encoding out of a HEAD answer when they compress on the fly.
			resp = c.fetch.do(ctx, request{method: http.MethodGet, url: list[i], allow: c.siteOnly, measure: true})
		}
		c.mu.Lock()
		c.result.Resources[list[i]] = resp
		c.mu.Unlock()
		c.progress("Measuring files", list[i])
	})
}

// checkLinks asks for the links that were not crawled as pages: files,
// nofollow links, pages past the budget and other websites.
func (c *crawler) checkLinks(ctx context.Context) {
	var list []string
	seen := map[string]bool{}
	add := func(address string) {
		key := Key(address)
		if address == "" || seen[key] || c.result.Checks[key] != nil {
			return
		}
		seen[key] = true
		if r := c.result.Resources[key]; r != nil {
			c.result.Checks[key] = r
			return
		}
		u, err := url.Parse(key)
		if err != nil || c.opts.SkipExternal && !sameSite(u.Host, c.site.Host) {
			return
		}
		if len(list) >= c.opts.MaxLinks {
			c.result.Incomplete = true
			return
		}
		list = append(list, key)
	}
	for _, page := range c.result.Pages {
		for _, link := range page.Doc.Links {
			add(link.URL)
		}
	}
	c.done = 0
	c.each(len(list), func(i int) {
		resp := c.head(ctx, list[i], false)
		if errors.Is(resp.Err, errRobots) {
			c.skip(resp.Final)
		}
		c.mu.Lock()
		c.result.Checks[list[i]] = resp
		c.mu.Unlock()
		c.progress("Checking links", list[i])
	})
}

// head asks for headers only. Some servers answer HEAD wrongly, so a failure
// or a missing size is confirmed with GET before it is believed.
func (c *crawler) head(ctx context.Context, address string, needSize bool) *Response {
	resp := c.fetch.do(ctx, request{method: http.MethodHead, url: address, allow: c.siteOnly})
	if errors.Is(resp.Err, errRobots) || ctx.Err() != nil {
		return resp
	}
	if resp.Err != nil || resp.Status >= 400 || needSize && resp.Wire < 0 {
		return c.fetch.do(ctx, request{method: http.MethodGet, url: address, allow: c.siteOnly, measure: needSize})
	}
	return resp
}

// siteOnly applies robots.txt to the audited site. Checking that a link to
// another site works is a single request, as when a visitor clicks it.
func (c *crawler) siteOnly(ctx context.Context, u *url.URL) bool {
	return !sameSite(u.Host, c.site.Host) || c.allowed(ctx, u)
}

func (c *crawler) siteProbes(ctx context.Context) {
	c.result.Missing = c.fetch.do(ctx, request{method: http.MethodGet, url: origin(c.site) + missingPath, allow: c.allowed})
	if c.site.Scheme == "https" && c.site.Port() == "" {
		plain := *c.site
		plain.Scheme = "http"
		c.result.PlainHTTP = c.fetch.do(ctx, request{method: http.MethodGet, url: plain.String(), allow: c.siteOnly})
	}
}

// each runs work(0..n-1) on a few goroutines and waits for all of them.
func (c *crawler) each(n int, work func(int)) {
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, c.opts.Workers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				work(i)
			}
		}()
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (c *crawler) skip(address string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key := Key(address); !c.skipped[key] {
		c.skipped[key] = true
		c.result.Skipped = append(c.result.Skipped, key)
	}
}

func (c *crawler) progress(stage, address string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done++
	if c.opts.Progress != nil {
		c.opts.Progress(stage, c.done, address)
	}
}

func contentType(h http.Header) string {
	kind, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return "unknown"
	}
	return kind
}

func isHTML(h http.Header) bool {
	kind := contentType(h)
	return kind == "text/html" || kind == "application/xhtml+xml"
}
