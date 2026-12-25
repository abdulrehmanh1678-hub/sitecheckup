// Package audit applies a fixed set of rules to a crawled site and turns the
// result into a scored report.
package audit

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"time"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/crawl"
)

// SchemaVersion changes when the JSON report changes in a way that would
// break a program reading it.
const SchemaVersion = 1

// TopFixes is how many issues the report puts under "fix these first".
const TopFixes = 5

// Severity says how much a problem matters to visitors or to search ranking.
type Severity string

// The three severities, most serious first.
const (
	High   Severity = "high"
	Medium Severity = "medium"
	Low    Severity = "low"
)

// deduction is the most points a problem can take off its category's 100.
func (s Severity) deduction() float64 {
	switch s {
	case High:
		return 25
	case Medium:
		return 10
	default:
		return 4
	}
}

func (s Severity) rank() int {
	switch s {
	case High:
		return 0
	case Medium:
		return 1
	default:
		return 2
	}
}

// Category groups rules the way a client thinks about a website.
type Category string

// The categories, in report order.
const (
	SEO           Category = "Search engines"
	Links         Category = "Links and files"
	Accessibility Category = "Accessibility"
	Speed         Category = "Speed"
	Security      Category = "Security"
)

// Categories lists each category with its share of the overall score.
var Categories = []struct {
	Name   Category
	Weight float64
}{
	{SEO, 0.25}, {Links, 0.20}, {Accessibility, 0.20}, {Speed, 0.20}, {Security, 0.15},
}

// Finding is one place where a rule was broken.
type Finding struct {
	Page    string `json:"page,omitempty"` // empty for a site-wide finding
	Detail  string `json:"detail,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

// Issue is a broken rule with everything found for it.
type Issue struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Category      Category  `json:"category"`
	Severity      Severity  `json:"severity"`
	Why           string    `json:"why"`
	Fix           string    `json:"fix"`
	SiteWide      bool      `json:"site_wide"`
	AffectedPages int       `json:"affected_pages"`
	Findings      []Finding `json:"findings"`
	// Gain is how far the overall score would rise if only this were fixed.
	Gain float64 `json:"gain"`

	points float64
}

// Passed is a rule the site met.
type Passed struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Category Category `json:"category"`
}

// CategoryScore is the result for one category.
type CategoryScore struct {
	Name   Category `json:"name"`
	Score  int      `json:"score"`
	Issues int      `json:"issues"`
	Passed int      `json:"passed"`
}

// PageSummary is one row of the page list.
type PageSummary struct {
	URL    string `json:"url"`
	Title  string `json:"title"`
	Depth  int    `json:"depth"`
	WaitMS int64  `json:"wait_ms"`
	Bytes  int64  `json:"bytes"`
	Files  int    `json:"files"`
	Words  int    `json:"words"`
	Issues int    `json:"issues"`
}

// Stats are the headline numbers of the crawl.
type Stats struct {
	Pages        int   `json:"pages"`
	LinksChecked int   `json:"links_checked"`
	Files        int   `json:"files"`
	AverageBytes int64 `json:"average_page_bytes"`
	MedianWaitMS int64 `json:"median_wait_ms"`
	Skipped      int   `json:"skipped"`
	ElapsedMS    int64 `json:"elapsed_ms"`
}

// Report is the full result of an audit.
type Report struct {
	Schema    int       `json:"schema"`
	Tool      string    `json:"tool"`
	Site      string    `json:"site"`
	Generated time.Time `json:"generated"`
	Score     int       `json:"score"`
	Grade     string    `json:"grade"`
	// ScoreAfterTop is the score the site would have once the first TopFixes
	// issues are fixed.
	ScoreAfterTop int             `json:"score_after_top_fixes"`
	Categories    []CategoryScore `json:"categories"`
	Stats         Stats           `json:"stats"`
	Issues        []Issue         `json:"issues"`
	Passed        []Passed        `json:"passed"`
	Pages         []PageSummary   `json:"pages"`
	Notes         []string        `json:"notes"`
}

// Rule is one check.
type Rule struct {
	ID       string
	Title    string // says what is wrong
	Good     string // says what is right, for the list of passed checks
	Category Category
	Severity Severity
	Why      string
	Fix      string

	content bool                   // judges text, images or controls, which a script-built page doesn't have yet
	applies func(*crawl.Site) bool // nil means always
	check   func(*crawl.Site, addFunc)
}

// addFunc records a finding. A nil page makes it site-wide.
type addFunc func(page *crawl.Page, detail, snippet string)

// Run checks site against every rule that is not named in ignore.
func Run(site *crawl.Site, tool string, ignore []string) (*Report, error) {
	skip := map[string]bool{}
	for _, id := range ignore {
		if Lookup(id) == nil {
			return nil, fmt.Errorf("there is no rule called %q", id)
		}
		skip[id] = true
	}

	report := &Report{
		Schema:    SchemaVersion,
		Tool:      tool,
		Site:      site.Start,
		Generated: site.Started.UTC().Truncate(time.Second),
		Issues:    []Issue{},
		Passed:    []Passed{},
		Notes:     notes(site, ignore),
	}
	perPage := map[string]int{}
	built := scriptBuilt(site)
	for _, rule := range Rules {
		if skip[rule.ID] || rule.applies != nil && !rule.applies(site) {
			continue
		}
		issue, pages := evaluate(rule, site)
		if len(issue.Findings) == 0 {
			if rule.content && built == len(site.Pages) {
				continue // nothing was there to judge, which is not the same as passing
			}
			report.Passed = append(report.Passed, Passed{rule.ID, rule.Good, rule.Category})
			continue
		}
		for _, page := range pages {
			perPage[page]++
		}
		report.Issues = append(report.Issues, issue)
	}
	score(report)
	summarise(report, site, perPage)
	return report, nil
}

func evaluate(rule Rule, site *crawl.Site) (Issue, []string) {
	issue := Issue{
		ID: rule.ID, Title: rule.Title, Category: rule.Category, Severity: rule.Severity,
		Why: rule.Why, Fix: rule.Fix, Findings: []Finding{},
	}
	seen := map[string]bool{}
	var pages []string
	rule.check(site, func(page *crawl.Page, detail, snippet string) {
		finding := Finding{Detail: detail, Snippet: snippet}
		if page == nil {
			issue.SiteWide = true
		} else {
			finding.Page = page.Final
			if !seen[page.Key] {
				seen[page.Key] = true
				pages = append(pages, page.Final)
			}
		}
		issue.Findings = append(issue.Findings, finding)
	})
	issue.AffectedPages = len(pages)

	share := 1.0
	if !issue.SiteWide {
		share = float64(len(pages)) / float64(len(site.Pages))
	}
	// A problem on one page still costs 40% of the full amount: it is still
	// a problem, and on a small site one page is a lot of the site.
	issue.points = rule.Severity.deduction() * (0.4 + 0.6*share)
	return issue, pages
}

// score fills in the category scores, the overall score and what each fix
// would be worth, and puts the issues in the order to fix them.
func score(r *Report) {
	counts := map[Category]*CategoryScore{}
	for _, c := range Categories {
		counts[c.Name] = &CategoryScore{Name: c.Name}
	}
	for _, p := range r.Passed {
		counts[p.Category].Passed++
	}
	for _, issue := range r.Issues {
		counts[issue.Category].Issues++
	}
	overall, byCategory := total(r, func(int) bool { return false })
	for _, c := range Categories {
		counts[c.Name].Score = round(byCategory[c.Name])
		if counts[c.Name].Issues+counts[c.Name].Passed > 0 {
			r.Categories = append(r.Categories, *counts[c.Name])
		}
	}
	r.Score = round(overall)
	r.Grade = Grade(r.Score)
	for i := range r.Issues {
		without, _ := total(r, func(j int) bool { return j == i })
		r.Issues[i].Gain = math.Round((without-overall)*10) / 10
	}
	sort.SliceStable(r.Issues, func(i, j int) bool {
		a, b := r.Issues[i], r.Issues[j]
		if a.Severity != b.Severity {
			return a.Severity.rank() < b.Severity.rank()
		}
		return a.Gain > b.Gain
	})
	after, _ := total(r, func(i int) bool { return i < TopFixes })
	r.ScoreAfterTop = round(after)
}

// total works out the scores, leaving out the issues that skip names.
func total(r *Report, skip func(i int) bool) (float64, map[Category]float64) {
	scores := map[Category]float64{}
	used := map[Category]bool{}
	for _, p := range r.Passed {
		scores[p.Category], used[p.Category] = 100, true
	}
	for _, issue := range r.Issues {
		scores[issue.Category], used[issue.Category] = 100, true
	}
	for i, issue := range r.Issues {
		if !skip(i) {
			scores[issue.Category] -= issue.points
		}
	}
	var sum, weights float64
	for _, c := range Categories {
		if !used[c.Name] {
			continue
		}
		scores[c.Name] = max(scores[c.Name], 0)
		sum += c.Weight * scores[c.Name]
		weights += c.Weight
	}
	if weights == 0 {
		return 100, scores
	}
	return sum / weights, scores
}

// round never shows 100 while something is still wrong.
func round(score float64) int {
	if score < 100 {
		return min(int(math.Round(score)), 99)
	}
	return 100
}

// Grade turns a score into a letter.
func Grade(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 80:
		return "B"
	case score >= 70:
		return "C"
	case score >= 60:
		return "D"
	default:
		return "F"
	}
}

func summarise(r *Report, site *crawl.Site, issues map[string]int) {
	var bytes int64
	var waits []int64
	for _, page := range site.Pages {
		weight, files := pageWeight(site, page)
		row := PageSummary{
			URL: page.Final, Depth: page.Depth, WaitMS: page.Wait.Milliseconds(),
			Bytes: weight, Files: files, Words: page.Doc.Words, Issues: issues[page.Final],
		}
		if len(page.Doc.Titles) > 0 {
			row.Title = page.Doc.Titles[0]
		}
		bytes += weight
		waits = append(waits, row.WaitMS)
		r.Pages = append(r.Pages, row)
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	r.Stats = Stats{
		Pages:        len(site.Pages),
		LinksChecked: len(site.Checks),
		Files:        len(site.Resources),
		AverageBytes: bytes / int64(len(site.Pages)),
		MedianWaitMS: waits[len(waits)/2],
		Skipped:      len(site.Skipped),
		ElapsedMS:    site.Elapsed.Milliseconds(),
	}
}

// pageWeight adds up the page and the images, scripts and stylesheets it
// names, each counted once.
func pageWeight(site *crawl.Site, page *crawl.Page) (bytes int64, files int) {
	bytes = max(page.Wire, 0)
	seen := map[string]bool{}
	for _, address := range pageFiles(page) {
		key := crawl.Key(address)
		r := site.Resources[key]
		if r == nil || seen[key] || r.Err != nil || r.Status >= 400 {
			continue
		}
		seen[key] = true
		bytes += max(r.Wire, 0)
		files++
	}
	return bytes, files
}

func pageFiles(page *crawl.Page) []string {
	var out []string
	add := func(address string) {
		if address != "" {
			out = append(out, address)
		}
	}
	for _, s := range page.Doc.Stylesheets {
		add(s)
	}
	for _, s := range page.Doc.Scripts {
		add(s.URL)
	}
	for _, i := range page.Doc.Images {
		add(i.URL)
	}
	return out
}

func notes(site *crawl.Site, ignore []string) []string {
	out := []string{}
	if site.Incomplete {
		out = append(out, "The site is larger than the limit set for this audit, so some pages or links were not checked.")
	}
	if n := len(site.Skipped); n > 0 {
		out = append(out, fmt.Sprintf("%s left out because robots.txt or the audit settings exclude them.", plural(n, "address was", "addresses were")))
	}
	if n := scriptBuilt(site); n > 0 {
		out = append(out, fmt.Sprintf("%s itself in the browser with JavaScript, which this audit does not run. Headings, images, links and forms that appear later were not checked, so look at them by hand.", plural(n, "page builds", "pages build")))
	}
	unsure := 0
	for _, r := range site.Checks {
		if r.Err == nil && r.Unsure() {
			unsure++
		}
	}
	if unsure > 0 {
		out = append(out, fmt.Sprintf("%s asked for a sign-in or turned the checker away. They are not counted as broken, so check them by hand.", plural(unsure, "link", "links")))
	}
	if len(ignore) > 0 {
		out = append(out, fmt.Sprintf("%s switched off for this audit.", plural(len(ignore), "check was", "checks were")))
	}
	return out
}

func scriptBuilt(site *crawl.Site) int {
	n := 0
	for _, p := range site.Pages {
		if p.Doc.ScriptBuilt {
			n++
		}
	}
	return n
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Short shows an address on the audited site as a path and any other in full.
func Short(site, address string) string {
	base, err1 := url.Parse(site)
	u, err2 := url.Parse(address)
	if err1 != nil || err2 != nil || u.Host != base.Host || u.Scheme != base.Scheme {
		return address
	}
	out := u.EscapedPath()
	if out == "" {
		out = "/"
	}
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}
